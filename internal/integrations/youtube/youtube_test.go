package youtube_test

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/integrations/youtube"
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

const (
	expired  = `{"access_token":"old","refresh_token":"refresh","expiry":"2020-01-01T00:00:00Z"}`
	tokenURL = "https://oauth2.googleapis.com/token"
)

func TestARefreshedTokenIsKept(t *testing.T) {
	l := apptest.WithLists(t)
	l.Web = map[string]string{tokenURL: `{"access_token":"new","expires_in":3600}`}
	l.Do(`UPDATE settings SET value = ? WHERE name = 'youtube-token'`, expired)
	for range 3 {
		if _, err := l.App.YouTube.Lists(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	kept, err := l.Store.Setting(t.Context(), "youtube-token")
	if err != nil || len(l.Asked) != 1 || !strings.Contains(kept, `"new"`) || !strings.Contains(kept, `"refresh"`) {
		t.Errorf("asked %q and kept %s, %v", l.Asked, kept, err)
	}
}

func TestAnEndedSignInIsForgottenUnlessThereIsANewOne(t *testing.T) {
	for _, again := range []string{"", `{"access_token":"again"}`} {
		l := apptest.WithLists(t)
		l.Do(`UPDATE settings SET value = ? WHERE name = 'youtube-token'`, expired)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if again != "" {
				if err := l.Store.SetSetting(r.Context(), "youtube-token", again); err != nil {
					t.Error(err)
				}
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":"invalid_grant"}`)
		}))
		defer server.Close()
		l.App.YouTube.SetTokenURL(server.URL)
		if err := l.App.YouTube.SyncAll(t.Context()); err == nil || errors.Is(err, youtube.ErrConnect) != (again == "") {
			t.Errorf("got %v", err)
		}
		if kept, err := l.Store.Setting(t.Context(), "youtube-token"); err != nil || kept != again {
			t.Errorf("kept %q, %v", kept, err)
		}
	}
}

func TestARefreshDoesNotUndoDisconnecting(t *testing.T) {
	l := apptest.WithLists(t)
	l.Do(`UPDATE settings SET value = ? WHERE name = 'youtube-token'`, expired)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := l.App.YouTube.Disconnect(r.Context()); err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"access_token":"new","expires_in":3600}`)
	}))
	defer server.Close()
	l.App.YouTube.SetTokenURL(server.URL)
	if _, err := l.App.YouTube.Lists(t.Context()); err == nil || l.App.YouTube.Connected(t.Context()) {
		t.Errorf("got %v, and connected again", err)
	}
}

func TestAHangingConnectionTimesOut(t *testing.T) {
	l := apptest.WithLists(t)
	hang := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-hang }))
	defer server.Close()
	defer close(hang)
	for name, token := range map[string]string{"YouTube": `{"access_token":"token"}`, "the sign-in": expired} {
		y := youtube.New(l.Config.Google, "", &http.Client{Timeout: 50 * time.Millisecond}, l.Store, nil)
		y.API = server.URL
		y.SetTokenURL(server.URL)
		l.Do(`UPDATE settings SET value = ? WHERE name = 'youtube-token'`, token)
		done := make(chan error, 1)
		go func() {
			_, err := y.Lists(t.Context())
			done <- err
		}()
		select {
		case err := <-done:
			if err == nil {
				t.Errorf("%s worked", name)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("%s is still being waited for", name)
		}
	}
}

func TestEndlessPagesAreAnError(t *testing.T) {
	l := apptest.WithLists(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `{"items":[{"id":"one"}],"nextPageToken":"again"}`)
	}))
	defer server.Close()
	l.YouTubeAPI = server.URL
	l.Build()
	if lists, err := l.App.YouTube.Lists(t.Context()); err == nil {
		t.Errorf("got %d playlists", len(lists))
	}
	if entries, err := l.App.YouTube.Entries(t.Context(), "one"); err == nil {
		t.Errorf("got %d entries", len(entries))
	}
}
