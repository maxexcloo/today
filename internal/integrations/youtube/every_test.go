package youtube_test

import (
	"context"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/maxexcloo/today/internal/config"
	"github.com/maxexcloo/today/internal/integrations/youtube"
	"github.com/maxexcloo/today/internal/store"
)

type slowly func(*http.Request) string

// RoundTrip answers after a second.
func (answer slowly) RoundTrip(r *http.Request) (*http.Response, error) {
	time.Sleep(time.Second)
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(answer(r))), Request: r}, nil
}

// Likes are read after the playlists, so they are a little less than due when those are again.
func TestLikesAreReadEveryTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st, err := store.Open(filepath.Join(t.TempDir(), "today.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		if err := st.SetSetting(t.Context(), "youtube-token", `{"access_token":"token"}`); err != nil {
			t.Fatal(err)
		}
		playlists, likes := 0, 0
		client := &http.Client{Transport: slowly(func(r *http.Request) string {
			switch {
			case strings.HasSuffix(r.URL.Path, "/channels"):
				return `{"items":[{"contentDetails":{"relatedPlaylists":{"likes":"likes"}}}]}`
			case strings.HasSuffix(r.URL.Path, "/playlists"):
				playlists++
			case r.FormValue("playlistId") == "likes":
				likes++
			}
			return `{"items":[]}`
		})}
		ctx, stop := context.WithCancel(t.Context())
		youtube.New(config.Google{ID: "id", Secret: "secret"}, "https://today.example", client, st, nil).Start(ctx)
		time.Sleep(time.Hour + 5*time.Minute)
		stop()
		synctest.Wait()
		if playlists != 7 || likes != 7 {
			t.Errorf("read the playlists %d times and likes %d times, want 7 of each", playlists, likes)
		}
	})
}
