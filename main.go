// Today gathers Hacker News, Reddit, YouTube, Pocket Casts, Stremio and other feeds into one daily reading page.
package main

import (
	"context"
	"embed"
	"errors"
	"log"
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
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		server.Shutdown(shutdown)
	}()
	log.Print("Listening on ", server.Addr)
	if err := server.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
