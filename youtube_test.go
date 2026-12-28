package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

func (t listsTest) page(path string) string {
	response := httptest.NewRecorder()
	t.app.handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
	return response.Body.String()
}

func (t listsTest) later(id, value string) {
	t.Helper()
	if code := t.post("/item/"+id+"/watch", url.Values{"value": {value}}); code != http.StatusSeeOther {
		t.Fatalf("got %d", code)
	}
}

// syncLater syncs Later's playlist and checks how many changes were asked of YouTube in all.
func (t listsTest) syncLater(wantError bool, changes int) {
	t.Helper()
	if err := t.app.syncPlaylist(t.Context()); (err != nil) != wantError {
		t.Fatalf("got %v", err)
	}
	if len(t.youtube.changes) != changes {
		t.Fatalf("asked YouTube for %v", t.youtube.changes)
	}
}

func testLater(t *testing.T) listsTest {
	l := testLists(t)
	if err := l.app.store.save(t.Context(), item{Source: "youtube", ExternalID: "3", Title: "An older video", URL: "https://www.youtube.com/watch?v=older", At: time.Now().Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	return l
}

func TestLaterCarriesOnAfterARefusedVideo(t *testing.T) {
	l := testLater(t)
	l.youtube.refuses = map[string]string{"video": "videoNotFound"}
	l.later("2", "later")
	l.later("3", "later")
	l.syncLater(false, 2)
	l.syncLater(false, 2)
	if len(l.youtube.entries) != 1 {
		t.Errorf("got %v", l.youtube.entries)
	}
	if page := l.page("/?source=later"); !strings.Contains(page, "refused to add to the playlist: A video<") || strings.Count(page, "<article") != 2 {
		t.Errorf("got %s", page)
	}

	l.youtube.refuses = nil
	l.later("2", "")
	l.syncLater(false, 2)
	l.later("2", "later")
	l.syncLater(false, 3)
	if page := l.page("/?source=later"); len(l.youtube.entries) != 2 || strings.Contains(page, "refused") {
		t.Errorf("got %v and %s", l.youtube.entries, page)
	}
}

func TestLaterFullPlaylist(t *testing.T) {
	l := testLater(t)
	l.later("3", "later")
	l.syncLater(false, 1)

	// Taking one out makes room, so that goes first.
	l.later("2", "later")
	l.later("3", "watched")
	l.syncLater(false, 3)
	if want := []string{"POST /playlistItems", "DELETE /playlistItems", "POST /playlistItems"}; !slices.Equal(l.youtube.changes, want) {
		t.Errorf("asked YouTube for %v", l.youtube.changes)
	}

	l.youtube.full = true
	l.later("3", "later")
	l.syncLater(false, 4)
	l.syncLater(false, 4)
	if page := l.page("/?source=later"); !strings.Contains(page, "playlist is full, so these were not added: An older video<") {
		t.Errorf("got %s", page)
	}
}

func TestLaterWaitsForItsPlaylistAndTheAllowance(t *testing.T) {
	l := testLater(t)
	l.later("2", "later")
	l.later("3", "later")
	l.youtube.spent = true
	l.syncLater(true, 1)
	l.youtube.spent, l.youtube.refuses = false, map[string]string{"video": "playlistNotFound"}
	l.syncLater(true, 2)
	l.youtube.refuses = nil
	l.syncLater(false, 4)
	if page := l.page("/?source=later"); len(l.youtube.entries) != 2 || strings.Contains(page, "not added") || strings.Contains(page, "refused") {
		t.Errorf("got %v and %s", l.youtube.entries, page)
	}
}

func TestFullPlaylistIsNotRetried(t *testing.T) {
	l := testLists(t)
	l.sync(false)
	lists, err := l.app.store.lists(t.Context(), "service = 'youtube' AND title = 'mine'")
	if err != nil {
		t.Fatal(err)
	}
	send := func(wantError bool, changes int) {
		t.Helper()
		if err := l.app.sendChanges(t.Context(), "youtube", playlists{l.app}); (err != nil) != wantError || len(l.youtube.changes) != changes {
			t.Fatalf("got %v and %v", err, l.youtube.changes)
		}
	}
	l.press("add")
	l.youtube.spent = true
	send(true, 0)
	l.youtube.spent, l.youtube.full = false, true
	send(false, 1)
	send(false, 1)
	const line = "playlist is full, so these were not added: A video<"
	path := "/?list=" + itoa(lists[0].ID)
	if page := l.page(path); !strings.Contains(page, line) || strings.Contains(page, "<article") {
		t.Errorf("got %s", page)
	}
	l.youtube.full = false
	l.press("add")
	send(false, 2)
	if page := l.page(path); strings.Contains(page, line) || !strings.Contains(page, "<article") {
		t.Errorf("got %s", page)
	}
}

func TestSubscriptionsRetryOnlyChannelsThatFailed(t *testing.T) {
	l := testLists(t)
	read := 0
	subscribed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		read++
		io.WriteString(w, `{"items":[{"snippet":{"resourceId":{"channelId":"busy"}}},{"snippet":{"resourceId":{"channelId":"gone"}}},{"snippet":{"resourceId":{"channelId":"works"}}}]}`)
	}))
	defer subscribed.Close()
	youtubeAPI = subscribed.URL // testLists puts back the real one.

	var tried []string
	busy := true
	feeds := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/categories":
			io.WriteString(w, `[{"id":7,"title":"`+subscriptionsCat+`"}]`)
		case r.Method == http.MethodGet:
			io.WriteString(w, `[]`)
		default:
			var added struct {
				Category int64  `json:"category_id"`
				URL      string `json:"feed_url"`
			}
			json.NewDecoder(r.Body).Decode(&added)
			channel := strings.TrimPrefix(added.URL, channelFeed)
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
	l.app.miniflux = &miniflux{client: feeds.Client(), url: feeds.URL}

	var s subscriptions
	sync := func(reads int, want ...string) {
		t.Helper()
		tried = nil
		if err := l.app.syncSubscriptions(t.Context(), &s); err != nil {
			t.Fatal(err)
		}
		slices.Sort(tried)
		if !slices.Equal(tried, want) || read != reads {
			t.Errorf("tried %q after %d reads", tried, read)
		}
	}
	sync(1, "busy", "gone", "works")
	sync(1) // Pressing Later syncs at once, which is too soon.
	s.tried = s.tried.Add(-listsEvery)
	sync(1, "busy")
	busy = false
	s.tried = s.tried.Add(-listsEvery)
	sync(1, "busy")
	s.tried = s.tried.Add(-listsEvery)
	sync(1)
	s.read = s.read.Add(-7 * time.Hour)
	sync(2, "busy", "gone", "works")
}
