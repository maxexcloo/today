package miniflux_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/store"
)

func TestMinifluxFirstRun(t *testing.T) {
	l, m := apptest.WithFeeds(t)
	var items []store.Item
	for n := range 5000 {
		id := int64(10 + n)
		link := "https://www.youtube.com/watch?v=old" + apptest.Itoa(id)
		m.Entries[id] = &apptest.Entry{URL: link, Status: "read", Changed: m.Clock}
		items = append(items, store.Item{Source: "youtube", ExternalID: apptest.Itoa(id), Title: "Old", URL: link, At: time.Now()})
	}
	if err := l.Store.Save(t.Context(), items...); err != nil {
		t.Fatal(err)
	}
	first := int64(4)                                                    // The oldest of those.
	l.Do(`UPDATE items SET read = 1 WHERE id IN (1, 3, 4)`)              // Opened here, 3 still unread there.
	l.Do(`INSERT INTO bookmarks (item_id, wanted, at) VALUES (3, 1, 1)`) // Not starred there.
	l.Do(`UPDATE items SET watch = 'watched' WHERE id = 5`)
	m.Entries[11].Starred, m.Entries[2].Starred = true, true

	l.Feeds(false)
	if !l.Opened(first) || !l.Opened(3) || l.Opened(5) || !l.Item(5).Read || l.Item(2).Read {
		t.Errorf("got %+v, %+v and %+v", l.Item(first), l.Item(3), l.Item(5))
	}
	if l.Item(2).Watch != "later" || l.Item(5).Watch != "watched" || l.Item(3).Bookmarked == 0 {
		t.Errorf("got %+v, %+v and %+v", l.Item(2), l.Item(5), l.Item(3))
	}
	unread, err := l.Items(t.Context(), `read = 0 AND source = 'youtube'`)
	if err != nil || len(unread) != 1 || m.Changes != 0 {
		t.Errorf("%d are unread and Miniflux was sent %d changes, %v", len(unread), m.Changes, err)
	}
}

func TestMinifluxBothWays(t *testing.T) {
	l, m := apptest.WithFeeds(t)
	l.Feeds(false)

	m.Change(3, func(e *apptest.Entry) { e.Status, e.Starred = "read", true })
	m.Change(2, func(e *apptest.Entry) { e.Starred = true })
	l.Feeds(false)
	if i := l.Item(3); !i.Read || l.Opened(3) || i.Bookmarked == 0 || l.Item(2).Watch != "later" {
		t.Errorf("got %+v and %+v", i, l.Item(2))
	}
	m.Change(3, func(e *apptest.Entry) { e.Status, e.Starred = "unread", false })
	m.Change(2, func(e *apptest.Entry) { e.Starred = false })
	l.Feeds(false)
	if i := l.Item(3); i.Read || i.Bookmarked != 0 || l.Item(2).Watch != "" {
		t.Errorf("got %+v and %+v", i, l.Item(2))
	}

	l.Tell("/item/3/read", "")
	l.Tell("/item/3/save", "1")
	l.Tell("/item/2/watch", "later")
	if e := m.Entries[3]; e.Status != "read" || !e.Starred || !m.Entries[2].Starred {
		t.Errorf("got %+v and %+v", e, m.Entries[2])
	}
	l.Feeds(false)
	if !l.Opened(3) {
		t.Error("hearing its own change back counts as skipping")
	}
	l.Tell("/item/3/save", "0")
	l.Tell("/item/2/watch", "")
	if m.Entries[3].Starred || m.Entries[2].Starred {
		t.Errorf("got %+v and %+v", m.Entries[3], m.Entries[2])
	}

	// Taking a star away is pressing Save off, so Karakeep loses only what was added from here.
	star := func(starred bool, kept int) {
		t.Helper()
		m.Change(3, func(e *apptest.Entry) { e.Starred = starred })
		l.Feeds(false)
		l.Sync(false)
		if (l.Item(3).Bookmarked != 0) != starred || len(l.Karakeep.Bookmarks) != kept {
			t.Errorf("got %+v and %v", l.Item(3), l.Karakeep.Bookmarks)
		}
	}
	star(true, 1)
	star(false, 0)
	l.Karakeep.Bookmarks["old"] = "https://example.com/entry"
	star(true, 1)
	star(false, 1)
}

func TestWaitingPressBeatsMiniflux(t *testing.T) {
	l, m := apptest.WithFeeds(t)
	l.Feeds(false)
	l.Tell("/item/3/read", "")
	m.Down = true
	l.Tell("/item/3/save", "1")
	l.Feeds(true)
	if i := l.Item(3); !i.Read || i.Bookmarked == 0 {
		t.Errorf("got %+v", i)
	}

	// The answer comes while a press is waiting.
	m.Down = false
	m.Change(3, func(e *apptest.Entry) { e.Status = "unread" })
	l.App.Miniflux.Reading().Lock() // As Update does.
	l.Do(`INSERT OR REPLACE INTO unsent (item_id, kind) VALUES (3, 'read')`)
	err := l.App.Miniflux.ReadChanges(t.Context())
	l.App.Miniflux.Reading().Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if !l.Item(3).Read {
		t.Error("the press was undone")
	}
	l.Feeds(false)
	if e := m.Entries[3]; e.Status != "read" || !e.Starred {
		t.Errorf("got %+v", e)
	}

	m.Change(3, func(e *apptest.Entry) { e.Status = "unread" })
	m.Empty = true
	l.Feeds(true)
	m.Empty = false
	l.Feeds(false)
	if l.Item(3).Read {
		t.Error("the change was missed after an empty page")
	}
}

func TestFeedsLeaveOutShorts(t *testing.T) {
	l := apptest.New(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/feeds" {
			fmt.Fprint(w, `[]`)
			return
		}
		if r.FormValue("after_entry_id") != "0" {
			fmt.Fprint(w, `{"entries":[]}`)
			return
		}
		fmt.Fprint(w, `{"entries":[
			{"id":1,"title":"A video","url":"https://www.youtube.com/watch?v=one","feed":{"title":"A channel"}},
			{"id":2,"title":"A Short","url":"https://www.youtube.com/shorts/two","feed":{"title":"A channel"}}]}`)
	}))
	defer server.Close()
	l.SetMiniflux(server.URL)
	if err := l.App.Miniflux.Update(t.Context()); err != nil {
		t.Fatal(err)
	}
	items, err := l.Items(t.Context(), "TRUE")
	if err != nil || len(items) != 1 || items[0].Title != "A video" {
		t.Errorf("got %+v, %v", items, err)
	}
	if last, _ := l.Store.Setting(t.Context(), "miniflux-entry"); last != "2" {
		t.Errorf("got %q as the last entry", last)
	}
}

func TestPressesShareOneSend(t *testing.T) {
	l, m := apptest.WithFeeds(t)
	l.App.Miniflux.Reading().Lock() // As a slow update does.
	before := runtime.NumGoroutine()
	for range 200 {
		l.App.Miniflux.SendNow()
	}
	more := runtime.NumGoroutine() - before
	l.Do(`UPDATE items SET read = 1 WHERE id = 3`)
	l.Do(`INSERT INTO unsent (item_id, kind) VALUES (3, 'read')`)
	l.App.Miniflux.SendNow()
	l.App.Miniflux.Reading().Unlock()
	if more > 5 {
		t.Errorf("%d are waiting to send", more)
	}
	for range 100 {
		m.Lock()
		read := m.Entries[3].Status == "read"
		m.Unlock()
		if read {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Error("the last press was never sent")
}
