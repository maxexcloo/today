package pocketcasts_test

import (
	"context"
	"io"
	"maps"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/integrations/pocketcasts"
	"github.com/maxexcloo/today/internal/store"
)

type slowly func(*http.Request) string

// RoundTrip answers after a second.
func (answer slowly) RoundTrip(r *http.Request) (*http.Response, error) {
	time.Sleep(time.Second)
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(answer(r))), Request: r}, nil
}

// Up Next sets when the next round is, so what is read after it is a little less than due by then.
func TestEachPartIsReadAsOftenAsItShouldBe(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st, err := store.Open(filepath.Join(t.TempDir(), "today.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		if err := st.SetSetting(t.Context(), apptest.PodcastToken, "refresh"); err != nil {
			t.Fatal(err)
		}
		asked := map[string]int{}
		client := &http.Client{Transport: slowly(func(r *http.Request) string {
			asked[r.URL.Path]++
			return `{"accessToken":"access","expiresIn":86400,"episodes":[],"playlists":[],"podcasts":[]}`
		})}
		ctx, stop := context.WithCancel(t.Context())
		pocketcasts.New(client, st).Start(ctx)
		time.Sleep(time.Hour + 5*time.Minute)
		stop()
		synctest.Wait()
		want := map[string]int{
			"/user/token": 1, "/up_next/list": 7, "/user/history": 7, "/user/in_progress": 7, "/user/playlist/list": 7,
			"/user/new_releases": 3, "/user/podcast/list": 3, "/user/starred": 3,
		}
		if !maps.Equal(asked, want) {
			t.Errorf("asked %v, want %v", asked, want)
		}
	})
}
