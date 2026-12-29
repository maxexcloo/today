// Today gathers Hacker News, Reddit, YouTube, Pocket Casts, Stremio and other feeds into one daily reading page.
package main

import (
	"context"
	"embed"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
	_ "time/tzdata"

	"github.com/maxexcloo/today/internal/config"
	"github.com/maxexcloo/today/internal/integrations"
	"github.com/maxexcloo/today/internal/store"
	"github.com/maxexcloo/today/internal/web"
)

//go:embed static templates
var files embed.FS

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	conf, err := config.Load(os.Getenv)
	if err != nil {
		log.Fatal(err)
	}
	st, err := store.Open(filepath.Join(conf.DataDir, "today.db"))
	if err != nil {
		log.Fatal(err)
	}
	defer st.Close()

	client := &http.Client{Timeout: 45 * time.Second}
	connected := integrations.New(conf, client, st)
	connected.Registry.Start(ctx)

	server := &http.Server{
		Addr:              ":" + conf.Port,
		Handler:           web.New(web.Options{Client: client, Files: files, Registry: connected.Registry, Store: st}),
		ReadHeaderTimeout: 10 * time.Second,
	}
	listener, err := net.Listen("tcp", server.Addr)
	if err != nil {
		log.Fatal(err)
	}
	log.Print("Listening on ", server.Addr)
	if err := serve(ctx, server, listener); err != nil {
		log.Fatal(err)
	}
}

// serve answers requests until the context ends, and then finishes those in progress.
func serve(ctx context.Context, server *http.Server, listener net.Listener) error {
	failed := make(chan error, 1)
	go func() { failed <- server.Serve(listener) }()
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdown); err != nil {
		log.Printf("Shutting down: %v", err) // Such as a video still playing.
	}
	return nil
}
