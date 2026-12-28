// Today gathers Hacker News, Reddit, YouTube, Pocket Casts and other feeds into one daily reading page.
package main

import (
	"cmp"
	"context"
	"errors"
	"html/template"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	_ "time/tzdata"
)

type app struct {
	ai       *ai
	client   *http.Client
	karakeep *karakeep
	miniflux *miniflux
	pages    *template.Template
	podcasts *pocketCasts
	redlib   redlib
	store    *store
	youtube  *youtube

	reading sync.Mutex // Held while Miniflux is told or read, so an answer can't undo what it is being sent.

	mu     sync.Mutex
	status map[string]sourceStatus
}

type sourceStatus struct {
	Name    string
	Updated time.Time
	Next    time.Time // When it is fetched again.
	Failed  bool
}

func required(name string) string {
	value := os.Getenv(name)
	if value == "" {
		log.Fatalf("%s is required", name)
	}
	return strings.TrimRight(value, "/")
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	store, err := openStore(filepath.Join(required("DATA_DIR"), "today.db"))
	if err != nil {
		log.Fatal(err)
	}
	defer store.db.Close()

	client := &http.Client{Timeout: 45 * time.Second}
	a := &app{
		client:   client,
		podcasts: newPocketCasts(store),
		redlib:   redlib{client: client, pause: 3 * time.Second, public: required("REDLIB_PUBLIC_URL"), url: required("REDLIB_URL")},
		status:   map[string]sourceStatus{},
		store:    store,
	}
	go a.syncPodcasts(ctx)
	go a.poll(ctx, "Hacker News", 5*time.Minute, a.updateHackerNews)
	go a.poll(ctx, "Reddit", time.Hour, a.updateReddit)
	if os.Getenv("KARAKEEP_URL") != "" {
		a.karakeep = newKarakeep(client, required("KARAKEEP_API_KEY"), required("KARAKEEP_URL"))
		go a.syncKarakeep(ctx)
	}
	if os.Getenv("MINIFLUX_URL") != "" {
		a.miniflux = &miniflux{client: client, key: required("MINIFLUX_API_KEY"), url: required("MINIFLUX_URL")}
		go a.poll(ctx, "Feeds", 5*time.Minute, a.updateFeeds)
	}
	if os.Getenv("OPENAI_BASE_URL") != "" {
		// Models can take longer to answer than other sources.
		a.ai = &ai{client: &http.Client{Timeout: 2 * time.Minute}, key: required("OPENAI_API_KEY"), model: required("OPENAI_MODEL"), url: required("OPENAI_BASE_URL")}
		go a.poll(ctx, "Ranking", 15*time.Minute, a.updateScores)
		go a.poll(ctx, "Briefing", time.Hour, a.updateBriefing)
	}
	if os.Getenv("GOOGLE_CLIENT_ID") != "" {
		a.youtube = newYouTube(required("GOOGLE_CLIENT_ID"), required("GOOGLE_CLIENT_SECRET"), required("PUBLIC_URL"), store)
		go a.syncYouTube(ctx)
	}

	address := ":" + cmp.Or(os.Getenv("PORT"), "8080")
	server := &http.Server{Addr: address, Handler: a.handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		server.Shutdown(shutdown)
	}()
	log.Print("Listening on ", address)
	if err := server.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}

// poll runs update now and then at every interval, keeping its outcome for the page's footer.
func (a *app) poll(ctx context.Context, name string, interval time.Duration, update func(context.Context) error) {
	for {
		err := update(ctx)
		if ctx.Err() != nil {
			return
		}
		a.note(name, interval, err)
		if err != nil {
			log.Printf("%s: %v", name, err)
		}
		if !wait(ctx, interval) {
			return
		}
	}
}

// note keeps how a source's update went for the page's footer.
func (a *app) note(name string, interval time.Duration, err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	status := a.status[name]
	status.Name, status.Failed, status.Next = name, err != nil, time.Now().Add(interval)
	if err == nil {
		status.Updated = time.Now()
	}
	a.status[name] = status
}

func wait(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}
