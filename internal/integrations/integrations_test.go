package integrations_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/config"
	"github.com/maxexcloo/today/internal/integration"
)

func TestOnlyWhatIsSetUpIsConfigured(t *testing.T) {
	bare := apptest.New(t)
	whole, _ := apptest.WithFeeds(t)
	whole.Config.BookOrbit = config.BookOrbit{Key: "key", PublicURL: "https://books.example", URL: "http://127.0.0.1:1"}
	whole.Config.HomeAssistant = config.Service{Key: "key", URL: "http://127.0.0.1:1"}
	whole.Config.Trakt = config.Trakt{ID: "id", Secret: "secret"}
	whole.SetModel("http://127.0.0.1:1")
	for name, test := range map[string]struct {
		app                   *apptest.Test
		configured, connected []string
	}{
		"nothing chosen": {bare, []string{"podcast", "hn", "reddit"}, []string{"hn", "reddit"}},
		"everything":     {whole, []string{"book", "podcast", "trakt", "youtube", "miniflux", "hn", "reddit", "karakeep", "ai", "homeassistant"}, []string{"book", "youtube", "miniflux", "hn", "reddit", "karakeep", "ai", "homeassistant"}},
	} {
		r := test.app.App.Registry
		var configured, connected []string
		for _, i := range r.All() {
			m := i.Meta()
			if m.Configured {
				configured = append(configured, m.ID)
			}
			if r.Connected(t.Context(), m.ID) {
				connected = append(connected, m.ID)
			}
			if m.Name == "" || i.Status().ID != m.ID {
				t.Errorf("%s: %+v has the status %+v", name, m, i.Status())
			}
		}
		if len(r.All()) != 10 || !slices.Equal(configured, test.configured) || !slices.Equal(connected, test.connected) {
			t.Errorf("%s: set up %q, connected %q", name, configured, connected)
		}
	}
}

func TestEachDoesWhatItsPagesAsk(t *testing.T) {
	l, _ := apptest.WithFeeds(t)
	l.SetModel("http://127.0.0.1:1")
	r := l.App.Registry
	able := func(name string, ok bool) {
		t.Helper()
		if !ok {
			t.Errorf("nothing is a %s", name)
		}
	}
	for _, id := range []string{integration.Karakeep, integration.YouTube} {
		_, ok := integration.Find[integration.Editor](r, id)
		able("list editor of "+id, ok)
	}
	if _, ok := integration.Find[integration.Editor](r, integration.PocketCasts); ok {
		t.Error("Pocket Casts' playlists can be changed")
	}
	for _, id := range []string{integration.HackerNews, integration.Reddit} {
		_, ok := integration.Find[integration.Discusser](r, id)
		able("discusser of "+id, ok)
	}
	for _, id := range []string{integration.Karakeep, integration.Miniflux, integration.PocketCasts, integration.YouTube} {
		_, ok := integration.Find[integration.Sender](r, id)
		able("sender to "+id, ok)
	}
	_, ok := integration.Find[integration.Library](r, integration.HackerNews)
	able("library", ok)
	_, ok = integration.Find[integration.Mirror](r, integration.Reddit)
	able("mirror", ok)
	_, ok = integration.Find[integration.Pairer](r, integration.PocketCasts)
	able("pairer", ok)
	_, ok = integration.Find[integration.Assistant](r, integration.AI)
	able("assistant", ok)
}

// The loops themselves run here, as they do in the app.
func TestLoopsSyncAtTheStartAndWhenAsked(t *testing.T) {
	l := apptest.WithPodcasts(t)
	l.Karakeep.Bookmarks["away"] = "https://example.com/away"
	l.YouTube.Entries["one"] = "elsewhere"
	r := l.App.Registry
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	since := func(started time.Time) {
		t.Helper()
		for _, i := range r.All() {
			id := i.Meta().ID
			if id != integration.Karakeep && id != integration.PocketCasts && id != integration.YouTube {
				continue
			}
			for deadline := time.Now().Add(10 * time.Second); !i.Status().Updated.After(started); time.Sleep(5 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatalf("%s didn't sync: %+v", id, i.Status())
				}
			}
			if s := i.Status(); s.Failed || !s.Next.After(started) {
				t.Errorf("got %+v", s)
			}
		}
	}
	started := time.Now()
	r.Start(ctx)
	since(started)
	for path, want := range map[string]string{"/saved": "https://example.com/away", "/playlist?list=mine": "elsewhere", "/podcasts": "Episode 1"} {
		if page := l.Page(path); !strings.Contains(page, want) {
			t.Errorf("%s: no %s in %s", path, want, page)
		}
	}
	asked := time.Now()
	r.SyncNow()
	since(asked)
}
