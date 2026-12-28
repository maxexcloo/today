package youtube_test

import (
	"maps"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/apptest"
)

func TestDisconnectKeepsEverythingButTheSignIn(t *testing.T) {
	l := apptest.WithLists(t)
	l.YouTube.Entries["one"] = "elsewhere"
	l.Sync(false)
	l.Watch("2", "later")
	before := l.Stored()
	if err := l.App.YouTube.Disconnect(t.Context()); err != nil {
		t.Fatal(err)
	}
	if after := l.Stored(); !maps.Equal(after, before) || after["lists"] == 0 || after["entries"] == 0 {
		t.Errorf("had %v, and has %v", before, after)
	}
	for name, want := range map[string]string{"youtube-token": "", "youtube-playlist": "behind-queue"} {
		if got, err := l.Store.Setting(t.Context(), name); err != nil || got != want {
			t.Errorf("%s is %q, %v", name, got, err)
		}
	}
	changes := len(l.YouTube.Changes)
	if err := l.App.YouTube.SyncQueue(t.Context()); err == nil || len(l.YouTube.Changes) != changes {
		t.Errorf("got %v after sending %q", err, l.YouTube.Changes[changes:])
	}
	if l.App.YouTube.Connected(t.Context()) || l.Item(2).Watch != "later" {
		t.Error("it is still connected, or Queue has lost its video")
	}
}

func TestDisconnectingDuringASyncIsNoFailure(t *testing.T) {
	l := apptest.WithLists(t)
	asked := make(chan error, 100)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked <- l.App.YouTube.Disconnect(r.Context())
		http.Error(w, "{}", http.StatusBadGateway)
	}))
	defer server.Close()
	l.App.YouTube.API = server.URL
	l.App.YouTube.Start(t.Context())
	if err := <-asked; err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if now := l.App.YouTube.Status(); now.Failed || !now.Next.IsZero() || len(asked) != 0 {
		t.Errorf("got %+v after %d more requests", now, len(asked))
	}
}
