package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"
)

// testMiniflux holds entries by ID and gives them as Miniflux does.
type testMiniflux struct {
	sync.Mutex
	down, empty bool
	entries     map[int64]*testEntry
	feeds       []object
	asked       int // How many times for entries.
	changes     int
	clock       time.Time
}

type testEntry struct {
	url, status string
	feed        object
	starred     bool
	changed     time.Time
}

// change is something the reader does in Miniflux.
func (m *testMiniflux) change(id int64, change func(e *testEntry)) {
	m.Lock()
	defer m.Unlock()
	m.clock = m.clock.Add(time.Hour)
	change(m.entries[id])
	m.entries[id].changed = m.clock
}

func (m *testMiniflux) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.Lock()
	defer m.Unlock()
	if m.down {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	if r.Method == http.MethodPut {
		var update struct {
			EntryIDs []int64 `json:"entry_ids"`
			Starred  *bool
			Status   string
		}
		json.NewDecoder(r.Body).Decode(&update)
		m.changes++
		m.clock = m.clock.Add(time.Hour)
		for _, id := range update.EntryIDs {
			e := m.entries[id]
			if e == nil {
				continue
			}
			e.changed = m.clock
			if update.Starred != nil {
				e.starred = *update.Starred
			}
			if update.Status != "" {
				e.status = update.Status
			}
		}
		return
	}
	if r.URL.Path == "/v1/feeds" {
		json.NewEncoder(w).Encode(append([]object{}, m.feeds...))
		return
	}
	m.asked++
	query := r.URL.Query()
	after, _ := strconv.ParseInt(query.Get("after_entry_id"), 10, 64)
	changedAfter, _ := strconv.ParseInt(query.Get("changed_after"), 10, 64)
	limit, _ := strconv.Atoi(query.Get("limit"))
	var ids []int64
	for id, e := range m.entries {
		if id > after && e.changed.After(time.Unix(changedAfter, 0)) && (query.Get("status") == "" || query.Get("status") == e.status) && (query.Get("starred") == "" || e.starred) {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	if query.Get("order") == "changed_at" {
		slices.SortFunc(ids, func(x, y int64) int { return m.entries[y].changed.Compare(m.entries[x].changed) })
	}
	entries := []any{}
	for _, id := range ids[:min(limit, len(ids))] {
		if e := m.entries[id]; !m.empty || query.Get("order") == "changed_at" {
			feed := e.feed
			if feed == nil {
				feed = object{"title": "A feed"}
			}
			entries = append(entries, object{"id": id, "title": "Entry", "url": e.url, "status": e.status, "starred": e.starred, "changed_at": e.changed, "published_at": time.Now(), "feed": feed})
		}
	}
	json.NewEncoder(w).Encode(object{"entries": entries, "total": len(ids)})
}

// testSync has a feed entry as item 3 and the video that is item 2, both in Miniflux.
func testSync(t *testing.T) (listsTest, *testMiniflux) {
	l := testLists(t)
	start := time.Now().Add(-1000 * time.Hour)
	m := &testMiniflux{clock: start, entries: map[int64]*testEntry{
		2: {url: "https://www.youtube.com/watch?v=video", status: "unread", changed: start},
		3: {url: "https://example.com/entry", status: "unread", changed: start},
	}}
	server := httptest.NewServer(m)
	t.Cleanup(server.Close)
	l.app.miniflux = &miniflux{client: server.Client(), url: server.URL}
	if err := l.app.store.save(t.Context(), item{Source: "feed", ExternalID: "3", Title: "Entry", URL: "https://example.com/entry", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := l.app.store.setSetting(t.Context(), "miniflux-entry", "3"); err != nil {
		t.Fatal(err)
	}
	return l, m
}

func (t listsTest) feeds(wantError bool) {
	t.Helper()
	if err := t.app.updateFeeds(t.Context()); (err != nil) != wantError {
		t.Fatalf("got %v", err)
	}
}

func (t listsTest) item(id int64) item {
	t.Helper()
	i, err := t.app.store.item(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return i
}

func (t listsTest) do(query string, args ...any) {
	t.Helper()
	if err := t.app.store.exec(t.Context(), query, args...); err != nil {
		t.Fatal(err)
	}
}

func (t listsTest) opened(id int64) bool {
	t.Helper()
	items, err := t.app.store.items(t.Context(), isOpened+` AND id = ?`, id)
	if err != nil {
		t.Fatal(err)
	}
	return len(items) == 1
}

// tell presses a button's address and waits until Miniflux was tried.
func (t listsTest) tell(path, value string) {
	t.Helper()
	if code := t.post(path, url.Values{"value": {value}}); code != http.StatusSeeOther {
		t.Fatalf("%s: got %d", path, code)
	}
	t.app.sendPresses()
}

func TestMinifluxFirstRun(t *testing.T) {
	l, m := testSync(t)
	var items []item
	for n := range 5000 {
		id := int64(10 + n)
		link := "https://www.youtube.com/watch?v=old" + itoa(id)
		m.entries[id] = &testEntry{url: link, status: "read", changed: m.clock}
		items = append(items, item{Source: "youtube", ExternalID: itoa(id), Title: "Old", URL: link, At: time.Now()})
	}
	if err := l.app.store.save(t.Context(), items...); err != nil {
		t.Fatal(err)
	}
	first := int64(4)                                                    // The oldest of those.
	l.do(`UPDATE items SET read = 1 WHERE id IN (1, 3, 4)`)              // Opened here, 3 still unread there.
	l.do(`INSERT INTO bookmarks (item_id, wanted, at) VALUES (3, 1, 1)`) // Not starred there.
	l.do(`UPDATE items SET watch = 'watched' WHERE id = 5`)
	m.entries[11].starred, m.entries[2].starred = true, true

	l.feeds(false)
	if !l.opened(first) || !l.opened(3) || l.opened(5) || !l.item(5).Read || l.item(2).Read {
		t.Errorf("got %+v, %+v and %+v", l.item(first), l.item(3), l.item(5))
	}
	if l.item(2).Watch != "later" || l.item(5).Watch != "watched" || l.item(3).Bookmarked == 0 {
		t.Errorf("got %+v, %+v and %+v", l.item(2), l.item(5), l.item(3))
	}
	unread, err := l.app.store.items(t.Context(), `read = 0 AND source = 'youtube'`)
	if err != nil || len(unread) != 1 || m.changes != 0 {
		t.Errorf("%d are unread and Miniflux was sent %d changes, %v", len(unread), m.changes, err)
	}
}

func TestMinifluxBothWays(t *testing.T) {
	l, m := testSync(t)
	l.feeds(false)

	m.change(3, func(e *testEntry) { e.status, e.starred = "read", true })
	m.change(2, func(e *testEntry) { e.starred = true })
	l.feeds(false)
	if i := l.item(3); !i.Read || l.opened(3) || i.Bookmarked == 0 || l.item(2).Watch != "later" {
		t.Errorf("got %+v and %+v", i, l.item(2))
	}
	m.change(3, func(e *testEntry) { e.status, e.starred = "unread", false })
	m.change(2, func(e *testEntry) { e.starred = false })
	l.feeds(false)
	if i := l.item(3); i.Read || i.Bookmarked != 0 || l.item(2).Watch != "" {
		t.Errorf("got %+v and %+v", i, l.item(2))
	}

	l.tell("/item/3/read", "")
	l.tell("/item/3/save", "1")
	l.tell("/item/2/watch", "later")
	if e := m.entries[3]; e.status != "read" || !e.starred || !m.entries[2].starred {
		t.Errorf("got %+v and %+v", e, m.entries[2])
	}
	l.feeds(false)
	if !l.opened(3) {
		t.Error("hearing its own change back counts as skipping")
	}
	l.tell("/item/3/save", "0")
	l.tell("/item/2/watch", "watched")
	if m.entries[3].starred || m.entries[2].starred {
		t.Errorf("got %+v and %+v", m.entries[3], m.entries[2])
	}

	// Taking a star away is pressing Save off, so Karakeep loses only what was added from here.
	star := func(starred bool, kept int) {
		t.Helper()
		m.change(3, func(e *testEntry) { e.starred = starred })
		l.feeds(false)
		l.sync(false)
		if (l.item(3).Bookmarked != 0) != starred || len(l.karakeep.bookmarks) != kept {
			t.Errorf("got %+v and %v", l.item(3), l.karakeep.bookmarks)
		}
	}
	star(true, 1)
	star(false, 0)
	l.karakeep.bookmarks["old"] = "https://example.com/entry"
	star(true, 1)
	star(false, 1)
}

func TestWaitingPressBeatsMiniflux(t *testing.T) {
	l, m := testSync(t)
	l.feeds(false)
	l.tell("/item/3/read", "")
	m.down = true
	l.tell("/item/3/save", "1")
	l.feeds(true)
	if i := l.item(3); !i.Read || i.Bookmarked == 0 {
		t.Errorf("got %+v", i)
	}

	// The answer comes while a press is waiting.
	m.down = false
	m.change(3, func(e *testEntry) { e.status = "unread" })
	l.app.reading.Lock() // As updateFeeds does.
	l.do(unsent("read", "TRUE"), 3)
	err := l.app.readChanges(t.Context())
	l.app.reading.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if !l.item(3).Read {
		t.Error("the press was undone")
	}
	l.feeds(false)
	if e := m.entries[3]; e.status != "read" || !e.starred {
		t.Errorf("got %+v", e)
	}

	m.change(3, func(e *testEntry) { e.status = "unread" })
	m.empty = true
	l.feeds(true)
	m.empty = false
	l.feeds(false)
	if l.item(3).Read {
		t.Error("the change was missed after an empty page")
	}
}

func TestLikesBothWays(t *testing.T) {
	l := testLists(t)
	l.do(`UPDATE items SET rating = 1 WHERE id = 2`) // Liked before, so never sent or cleared.
	l.watch("1", "")
	read := func(wantError bool) {
		t.Helper()
		l.do(`UPDATE synced SET sent = 0`) // YouTube has had time to show it.
		if err := l.app.readLikes(t.Context(), &ratings{}); (err != nil) != wantError {
			t.Fatalf("got %v", err)
		}
	}
	send := func(changes int) {
		t.Helper()
		if err := l.app.sendLikes(t.Context()); err != nil || len(l.youtube.changes) != changes {
			t.Fatalf("got %v and %v", err, l.youtube.changes)
		}
	}
	rate := func(value string) {
		t.Helper()
		if code := l.post("/item/2/rating", url.Values{"value": {value}}); code != http.StatusSeeOther {
			t.Fatalf("got %d", code)
		}
	}
	expect := func(rating int) {
		t.Helper()
		if got := l.item(2).Rating; got != rating {
			t.Errorf("got %d, want %d", got, rating)
		}
	}
	read(false)
	send(0)
	expect(1)

	rate("0")
	send(1)
	if l.youtube.ratings["video"] != "none" {
		t.Errorf("got %v", l.youtube.ratings)
	}
	l.youtube.likes, l.youtube.ratings["video"] = []string{"video", "elsewhere"}, "like"
	read(false)
	expect(1)

	// Neither an error nor an empty answer takes it away.
	l.youtube.empty = true
	read(false)
	l.youtube.empty, l.youtube.down = false, true
	read(true)
	expect(1)
	l.youtube.down = false

	l.youtube.likes, l.youtube.ratings["video"] = nil, "none"
	rate("-1")
	read(false)
	expect(-1) // The press is still waiting.
	send(2)
	if l.youtube.ratings["video"] != "dislike" {
		t.Errorf("got %v", l.youtube.ratings)
	}
	l.youtube.ratings["video"] = "none"
	if err := l.app.readLikes(t.Context(), &ratings{}); err != nil {
		t.Fatal(err)
	}
	expect(-1) // YouTube may not show what was just sent yet.
	read(false)
	expect(0)
}

func TestQueueBothWays(t *testing.T) {
	l := testQueue(t)
	read := func(wantError bool) {
		t.Helper()
		l.do(`UPDATE synced SET sent = 0`)
		if _, err := (playlists{l.app}).lists(t.Context()); err != nil && !wantError {
			t.Fatal(err)
		}
		l.app.youtube.queue.at = time.Time{}
		if err := l.app.readQueue(t.Context()); (err != nil) != wantError {
			t.Fatalf("got %v", err)
		}
	}
	watching := func(id int64, want string) {
		t.Helper()
		if got := l.item(id).Watch; got != want {
			t.Errorf("item %d: got %q, want %q", id, got, want)
		}
	}
	l.watch("3", "later") // Never sent, so its absence there means nothing.
	l.youtube.entries["added"], l.youtube.entries["other"] = "video", "unknown"
	read(false)
	watching(2, "later")
	watching(3, "later")
	found, err := l.app.store.items(t.Context(), "watch = 'later' AND url = ?", videoURL("unknown"))
	if err != nil || len(found) != 1 || found[0].Section != "A channel" {
		t.Errorf("got %+v, %v", found, err)
	}
	l.syncQueue(false, 1)

	l.youtube.empty = true
	read(true)
	l.youtube.empty = false
	watching(2, "later")

	delete(l.youtube.entries, "added")
	read(false)
	watching(2, "")
	watching(3, "later")
	l.syncQueue(false, 1)

	// Pressed again after it was removed there, before that was heard of here.
	for id, video := range l.youtube.entries {
		if video == "older" {
			delete(l.youtube.entries, id)
		}
	}
	l.watch("3", "")
	l.watch("3", "later")
	read(false)
	watching(3, "later")
	l.syncQueue(false, 2)
	if len(l.youtube.entries) != 2 {
		t.Errorf("got %v", l.youtube.entries)
	}

	// Its own entry from Miniflux takes the place of one that came from the playlist.
	m := httptest.NewServer(&testMiniflux{entries: map[int64]*testEntry{9: {url: videoURL("unknown"), status: "unread", changed: time.Now()}}})
	defer m.Close()
	l.app.miniflux = &miniflux{client: m.Client(), url: m.URL}
	l.feeds(false)
	if found, err = l.app.store.items(t.Context(), "url = ?", videoURL("unknown")); err != nil || len(found) != 1 || found[0].ExternalID != "9" || found[0].Watch != "later" {
		t.Errorf("got %+v, %v", found, err)
	}
}

func TestKarakeepBookmarksInNoList(t *testing.T) {
	l := testLists(t)
	l.karakeep.bookmarks["away"] = "https://example.com/away"
	read := func(wantError bool) {
		t.Helper()
		if err := l.app.readBookmarks(t.Context()); (err != nil) != wantError {
			t.Fatalf("got %v", err)
		}
	}
	shown := func(want int) {
		t.Helper()
		if items, err := l.app.saved(t.Context()); err != nil || len(items) != want {
			t.Errorf("got %+v, %v", items, err)
		}
	}
	read(false)
	shown(1)
	if got := l.find("away", "saved"); len(got) != 1 {
		t.Errorf("search found %q", got)
	}

	l.post("/item/1/save", url.Values{"value": {"1"}})
	l.sync(false)
	shown(2)
	l.karakeep.empty = true
	read(true)
	l.karakeep.empty, l.karakeep.down = false, true
	read(true)
	l.karakeep.down = false
	shown(2)

	// One missing from the answer but still there stays.
	if err := l.app.checkGone(t.Context(), l.item(1)); err != nil || l.item(1).Bookmarked == 0 {
		t.Errorf("got %+v, %v", l.item(1), err)
	}
	delete(l.karakeep.bookmarks, "new")
	read(false)
	l.sync(false)
	shown(1)
	if l.item(1).Bookmarked != 0 || len(l.karakeep.bookmarks) != 1 {
		t.Errorf("got %+v and %v", l.item(1), l.karakeep.bookmarks)
	}

	// Pressing again after it was deleted there adds it again, and removing it here deletes only that.
	l.post("/item/1/save", url.Values{"value": {"1"}})
	l.sync(false)
	read(false)
	delete(l.karakeep.bookmarks, "new")
	l.post("/item/1/save", url.Values{"value": {"0"}})
	l.post("/item/1/save", url.Values{"value": {"1"}})
	read(false)
	l.sync(false)
	shown(2)
	l.post("/item/1/save", url.Values{"value": {"0"}})
	shown(1)
	l.sync(false)
	shown(1)
	if len(l.karakeep.bookmarks) != 1 || l.karakeep.bookmarks["away"] == "" {
		t.Errorf("got %v", l.karakeep.bookmarks)
	}
}

func TestEmptyListsKeepThoseHeld(t *testing.T) {
	l := testLists(t)
	l.karakeep.bookmarks["one"], l.karakeep.lists["mine"], l.youtube.entries["one"] = "https://example.com/one", []string{"one"}, "one"
	l.sync(false)
	l.do(`UPDATE lists SET read_at = 0`)
	l.karakeep.lists, l.youtube.empty = nil, true
	var read time.Time
	k := l.app.syncLists(t.Context(), "karakeep", karakeepLists{l.app}, &read)
	read = time.Time{}
	y := l.app.syncLists(t.Context(), "youtube", playlists{l.app}, &read)
	if k == nil || y == nil {
		t.Errorf("got %v and %v", k, y)
	}
	l.expectShown(1)
}
