package youtube_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/integrations/youtube"
	"github.com/maxexcloo/today/internal/store"
)

func TestSubscriptionsRetryOnlyChannelsThatFailed(t *testing.T) {
	l := apptest.WithLists(t)
	read := 0
	subscribed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		read++
		io.WriteString(w, `{"items":[{"snippet":{"resourceId":{"channelId":"busy"}}},{"snippet":{"resourceId":{"channelId":"gone"}}},{"snippet":{"resourceId":{"channelId":"works"}}}]}`)
	}))
	defer subscribed.Close()
	l.YouTubeAPI = subscribed.URL

	var tried []string
	busy := true
	feeds := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/categories":
			io.WriteString(w, `[{"id":7,"title":"YouTube Subscriptions"}]`)
		case r.Method == http.MethodGet:
			io.WriteString(w, `[]`)
		default:
			var added struct {
				Category int64  `json:"category_id"`
				URL      string `json:"feed_url"`
			}
			json.NewDecoder(r.Body).Decode(&added)
			channel := strings.TrimPrefix(added.URL, store.ChannelFeed)
			tried = append(tried, channel)
			switch {
			case added.Category != 7:
				w.WriteHeader(http.StatusBadRequest)
			case channel == "gone":
				w.WriteHeader(http.StatusInternalServerError)
				io.WriteString(w, `{"error_message":"fetcher: resource not found (404 status code)"}`)
			case channel == "busy" && busy:
				w.WriteHeader(http.StatusInternalServerError)
				io.WriteString(w, `{"error_message":"fetcher: service unavailable (503 status code)"}`)
			}
		}
	}))
	defer feeds.Close()
	l.SetMiniflux(feeds.URL)

	sync := func(reads int, want ...string) {
		t.Helper()
		tried = nil
		if err := l.App.YouTube.SyncSubscriptions(t.Context()); err != nil {
			t.Fatal(err)
		}
		slices.Sort(tried)
		if !slices.Equal(tried, want) || read != reads {
			t.Errorf("tried %q after %d reads", tried, read)
		}
	}
	sync(1, "busy", "gone", "works")
	sync(1) // Pressing Queue syncs at once, which is too soon.
	l.App.YouTube.Pass(youtube.RetryEvery, false)
	sync(1, "busy")
	busy = false
	l.App.YouTube.Pass(youtube.RetryEvery, false)
	sync(1, "busy")
	l.App.YouTube.Pass(youtube.RetryEvery, false)
	sync(1)
	l.App.YouTube.Pass(7*time.Hour, true)
	sync(2, "busy", "gone", "works")
}

func TestSubscriptionsAreListed(t *testing.T) {
	l := apptest.WithLists(t)
	answer, code := `{"items":[{"snippet":{"title":"Their Title","resourceId":{"channelId":"UCone"}}},{"snippet":{"title":"No Feed","resourceId":{"channelId":"UCtwo"}}}]}`, 200
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(code)
		fmt.Fprint(w, answer)
	}))
	defer server.Close()
	l.YouTubeAPI = server.URL
	m := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/categories":
			fmt.Fprint(w, `[{"id":7,"title":"YouTube Subscriptions"}]`)
		case r.URL.Path == "/v1/entries":
			fmt.Fprint(w, `{"entries":[]}`)
		case r.Method == http.MethodGet:
			json.NewEncoder(w).Encode([]integration.Object{apptest.FeedOf("UCone", "Feed Title"), apptest.FeedOf("UCadded", "Added in Miniflux")})
		}
	}))
	defer m.Close()
	l.SetMiniflux(m.URL)
	l.Feeds(false)
	want := []string{"/channel/UCadded Added in Miniflux 0", "/channel/UCtwo No Feed 0", "/channel/UCone Their Title 0"}
	for _, each := range []struct {
		answer string
		code   int
	}{{answer, 200}, {`{"items":[]}`, 200}, {``, 500}, {`{"items":[{"snippet":{}},{"snippet":{"title":"Their Title","resourceId":{"channelId":"UCone"}}}]}`, 200}} {
		answer, code = each.answer, each.code
		l.App.YouTube.ReadSubscriptions(t.Context())
		l.ExpectUnder("/youtube", want...)
	}
}

func TestOnlyWholeSubscriptionsRemoveFeeds(t *testing.T) {
	const one, two, unread = `{"snippet":{"resourceId":{"channelId":"UCone"}}}`, `{"snippet":{"resourceId":{"channelId":"UCtwo"}}}`, `{"snippet":{}}`
	for name, test := range map[string]struct {
		answer  string
		failed  bool
		changes []string
	}{
		"whole":        {`{"items":[` + one + `,` + two + `],"pageInfo":{"totalResults":2}}`, false, []string{"DELETE /v1/feeds/9", "POST /v1/feeds"}},
		"no total":     {`{"items":[` + one + `,` + two + `]}`, false, []string{"DELETE /v1/feeds/9", "POST /v1/feeds"}},
		"one unread":   {`{"items":[` + two + `,` + unread + `],"pageInfo":{"totalResults":2}}`, true, []string{"POST /v1/feeds"}},
		"some missing": {`{"items":[` + two + `],"pageInfo":{"totalResults":2}}`, true, []string{"POST /v1/feeds"}},
		"endless":      {`{"items":[` + one + `,` + two + `],"nextPageToken":"again"}`, true, []string{"POST /v1/feeds"}},
		"none":         {`{"items":[],"pageInfo":{"totalResults":2}}`, true, nil},
	} {
		t.Run(name, func(t *testing.T) {
			l := apptest.WithLists(t)
			subscribed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, test.answer) }))
			defer subscribed.Close()
			l.YouTubeAPI = subscribed.URL
			var changes []string
			feeds := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method != http.MethodGet:
					changes = append(changes, r.Method+" "+r.URL.Path)
				case r.URL.Path == "/v1/categories":
					io.WriteString(w, `[{"id":7,"title":"YouTube Subscriptions"}]`)
				default:
					fmt.Fprintf(w, `[{"id":8,"feed_url":"%[1]sUCone","category":{"id":7}},{"id":9,"feed_url":"%[1]sUCold","category":{"id":7}}]`, store.ChannelFeed)
				}
			}))
			defer feeds.Close()
			l.SetMiniflux(feeds.URL)
			if err := l.App.YouTube.SyncSubscriptions(t.Context()); (err != nil) != test.failed || !slices.Equal(changes, test.changes) {
				t.Errorf("got %v after %q", err, changes)
			}
		})
	}
}
