package youtube_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/store"
)

func testQueue(t *testing.T) *apptest.Test {
	l := apptest.WithLists(t)
	if err := l.Store.Save(t.Context(), store.Item{Source: "youtube", ExternalID: "3", Title: "An older video", URL: "https://www.youtube.com/watch?v=older", At: time.Now().Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	return l
}

func TestQueueCarriesOnAfterARefusedVideo(t *testing.T) {
	l := testQueue(t)
	l.YouTube.Refuses = map[string]string{"video": "videoNotFound"}
	l.Watch("2", "later")
	l.Watch("3", "later")
	l.SyncQueue(false, 2)
	l.SyncQueue(false, 2)
	if len(l.YouTube.Entries) != 1 {
		t.Errorf("got %v", l.YouTube.Entries)
	}
	if page := l.Page("/queue"); !strings.Contains(page, "refused to add to the playlist: A video<") || strings.Count(page, "<article") != 2 {
		t.Errorf("got %s", page)
	}

	l.YouTube.Refuses = nil
	l.Watch("2", "")
	l.SyncQueue(false, 2)
	l.Watch("2", "later")
	l.SyncQueue(false, 3)
	if page := l.Page("/queue"); len(l.YouTube.Entries) != 2 || strings.Contains(page, "refused") {
		t.Errorf("got %v and %s", l.YouTube.Entries, page)
	}
}

func TestQueueFullPlaylist(t *testing.T) {
	l := testQueue(t)
	l.Watch("3", "later")
	l.SyncQueue(false, 1)

	// Taking one out makes room, so that goes first.
	l.Watch("2", "later")
	l.Watch("3", "watched")
	l.SyncQueue(false, 3)
	if want := []string{"POST /playlistItems", "DELETE /playlistItems", "POST /playlistItems"}; !slices.Equal(l.YouTube.Changes, want) {
		t.Errorf("asked YouTube for %v", l.YouTube.Changes)
	}

	l.YouTube.Full = true
	l.Watch("3", "later")
	l.SyncQueue(false, 4)
	l.SyncQueue(false, 4)
	if page := l.Page("/queue"); !strings.Contains(page, "playlist is full, so these were not added: An older video<") {
		t.Errorf("got %s", page)
	}
}

func TestQueueWaitsForItsPlaylistAndTheAllowance(t *testing.T) {
	l := testQueue(t)
	l.Watch("2", "later")
	l.Watch("3", "later")
	l.YouTube.Spent = true
	l.SyncQueue(true, 1)
	l.YouTube.Spent, l.YouTube.Refuses = false, map[string]string{"video": "playlistNotFound"}
	l.SyncQueue(true, 2)
	l.YouTube.Refuses = nil
	l.SyncQueue(false, 4)
	if page := l.Page("/queue"); len(l.YouTube.Entries) != 2 || strings.Contains(page, "not added") || strings.Contains(page, "refused") {
		t.Errorf("got %v and %s", l.YouTube.Entries, page)
	}
}

func TestQueueBothWays(t *testing.T) {
	l := testQueue(t)
	read := func(wantError bool) {
		t.Helper()
		l.Do(`UPDATE synced SET sent = 0`)
		if _, err := l.App.YouTube.Lists(t.Context()); err != nil && !wantError {
			t.Fatal(err)
		}
		l.App.YouTube.ForgetQueue()
		if err := l.App.YouTube.ReadQueue(t.Context()); (err != nil) != wantError {
			t.Fatalf("got %v", err)
		}
	}
	watching := func(id int64, want string) {
		t.Helper()
		if got := l.Item(id).Watch; got != want {
			t.Errorf("item %d: got %q, want %q", id, got, want)
		}
	}
	l.Watch("3", "later") // Never sent, so its absence there means nothing.
	l.YouTube.Entries["added"], l.YouTube.Entries["other"] = "video", "unknown"
	read(false)
	watching(2, "later")
	watching(3, "later")
	found, err := l.Items(t.Context(), "watch = 'later' AND url = ?", store.VideoURL("unknown"))
	if err != nil || len(found) != 1 || found[0].Section != "A channel" {
		t.Errorf("got %+v, %v", found, err)
	}
	l.SyncQueue(false, 1)

	l.YouTube.Empty = true
	read(true)
	l.YouTube.Empty = false
	watching(2, "later")

	delete(l.YouTube.Entries, "added")
	read(false)
	watching(2, "")
	watching(3, "later")
	l.SyncQueue(false, 1)

	// Pressed again after it was removed there, before that was heard of here.
	for id, video := range l.YouTube.Entries {
		if video == "older" {
			delete(l.YouTube.Entries, id)
		}
	}
	l.Watch("3", "")
	l.Watch("3", "later")
	read(false)
	watching(3, "later")
	l.SyncQueue(false, 2)
	if len(l.YouTube.Entries) != 2 {
		t.Errorf("got %v", l.YouTube.Entries)
	}

	// Its own entry from Miniflux takes the place of one that came from the playlist.
	m := httptest.NewServer(&apptest.Miniflux{Entries: map[int64]*apptest.Entry{9: {URL: store.VideoURL("unknown"), Status: "unread", Changed: time.Now()}}})
	defer m.Close()
	l.SetMiniflux(m.URL)
	l.Feeds(false)
	if found, err = l.Items(t.Context(), "url = ?", store.VideoURL("unknown")); err != nil || len(found) != 1 || found[0].ExternalID != "9" || found[0].Watch != "later" {
		t.Errorf("got %+v, %v", found, err)
	}
}

func TestMovingFromQueueToAPlaylist(t *testing.T) {
	l, m := apptest.WithFeeds(t)
	l.YouTube.Holders = map[string]string{}
	l.Sync(false)
	l.Feeds(false)
	l.Tell("/item/2/watch", "later")
	l.SyncQueue(false, 1)
	round := func(changes int) {
		t.Helper()
		l.Sync(false)
		l.App.YouTube.ForgetQueue()
		if err := l.App.YouTube.ReadQueue(t.Context()); err != nil {
			t.Fatal(err)
		}
		l.SyncQueue(false, changes)
		l.Feeds(false)
	}
	move := func() {
		t.Helper()
		if code := l.Post("/item/2/move", url.Values{"from": {"0"}, "to": {apptest.Itoa(l.ListOf("youtube", "mine").ID)}}); code != http.StatusSeeOther {
			t.Fatalf("got %d", code)
		}
	}
	sent := m.Changes
	l.YouTube.Refuses = map[string]string{"video": "videoNotFound"}
	move()
	if page := l.Page("/queue/playlist"); strings.Contains(page, "<article") {
		t.Error("still shown in the Today playlist")
	}
	round(2)
	if l.Item(2).Watch != "later" || !m.Entries[2].Starred || m.Changes != sent || !strings.Contains(l.Page("/queue/playlist"), "<article") {
		t.Errorf("a refused video left Queue: %+v", l.Item(2))
	}

	// Pressing Queue again meanwhile keeps it there.
	l.YouTube.Refuses = nil
	move()
	l.Watch("2", "later")
	round(3)
	if l.Item(2).Watch != "later" || len(l.YouTube.Entries) != 2 {
		t.Errorf("got %+v and %v", l.Item(2), l.YouTube.Entries)
	}

	sent = m.Changes
	move()
	round(4)
	for range 2 {
		l.Do(`UPDATE synced SET sent = 0`)
		round(4)
	}
	if l.Item(2).Watch != "" || len(l.YouTube.Entries) != 1 || m.Entries[2].Starred || m.Changes != sent+1 {
		t.Errorf("got %+v and %v after %d changes in Miniflux", l.Item(2), l.YouTube.Holders, m.Changes-sent)
	}
	if page := l.Page("/queue"); strings.Count(page, "<article") != 1 {
		t.Errorf("got %s", page)
	}
}

func TestFullPlaylistIsNotRetried(t *testing.T) {
	l := apptest.WithLists(t)
	l.Sync(false)
	lists, err := l.Lists(t.Context(), "service = 'youtube' AND title = 'mine'")
	if err != nil {
		t.Fatal(err)
	}
	send := func(wantError bool, changes int) {
		t.Helper()
		if err := l.ListSync("youtube").Sync(t.Context()); (err != nil) != wantError || len(l.YouTube.Changes) != changes {
			t.Fatalf("got %v and %v", err, l.YouTube.Changes)
		}
	}
	l.Press("add")
	l.YouTube.Spent = true
	send(true, 0)
	l.YouTube.Spent, l.YouTube.Full = false, true
	send(false, 1)
	send(false, 1)
	const line = "playlist is full, so these were not added: A video<"
	path := lists[0].Address()
	if page := l.Page(path); !strings.Contains(page, line) || strings.Contains(page, "<article") {
		t.Errorf("got %s", page)
	}
	l.YouTube.Full = false
	l.Press("add")
	send(false, 2)
	if page := l.Page(path); strings.Contains(page, line) || !strings.Contains(page, "<article") {
		t.Errorf("got %s", page)
	}
}
