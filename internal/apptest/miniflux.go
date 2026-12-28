package apptest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
)

// Miniflux holds entries by ID and gives them as Miniflux does.
type Miniflux struct {
	sync.Mutex
	Down, Empty bool
	Entries     map[int64]*Entry
	Feeds       []integration.Object
	Asked       int // How many times for entries.
	Changes     int
	Clock       time.Time
}

type Entry struct {
	URL, Status string
	Feed        integration.Object
	Starred     bool
	Changed     time.Time
}

// Change is something the reader does in Miniflux.
func (m *Miniflux) Change(id int64, change func(e *Entry)) {
	m.Lock()
	defer m.Unlock()
	m.Clock = m.Clock.Add(time.Hour)
	change(m.Entries[id])
	m.Entries[id].Changed = m.Clock
}

// ServeHTTP answers as the service does.
func (m *Miniflux) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.Lock()
	defer m.Unlock()
	if m.Down {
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
		m.Changes++
		m.Clock = m.Clock.Add(time.Hour)
		for _, id := range update.EntryIDs {
			e := m.Entries[id]
			if e == nil {
				continue
			}
			e.Changed = m.Clock
			if update.Starred != nil {
				e.Starred = *update.Starred
			}
			if update.Status != "" {
				e.Status = update.Status
			}
		}
		return
	}
	if r.URL.Path == "/v1/feeds" {
		json.NewEncoder(w).Encode(append([]integration.Object{}, m.Feeds...))
		return
	}
	m.Asked++
	query := r.URL.Query()
	after, _ := strconv.ParseInt(query.Get("after_entry_id"), 10, 64)
	changedAfter, _ := strconv.ParseInt(query.Get("changed_after"), 10, 64)
	limit, _ := strconv.Atoi(query.Get("limit"))
	var ids []int64
	for id, e := range m.Entries {
		if id > after && e.Changed.After(time.Unix(changedAfter, 0)) && (query.Get("status") == "" || query.Get("status") == e.Status) && (query.Get("starred") == "" || e.Starred) {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	if query.Get("order") == "changed_at" {
		slices.SortFunc(ids, func(x, y int64) int { return m.Entries[y].Changed.Compare(m.Entries[x].Changed) })
	}
	entries := []any{}
	for _, id := range ids[:min(limit, len(ids))] {
		if e := m.Entries[id]; !m.Empty || query.Get("order") == "changed_at" {
			feed := e.Feed
			if feed == nil {
				feed = integration.Object{"title": "A feed"}
			}
			entries = append(entries, integration.Object{"id": id, "title": "Entry", "url": e.URL, "status": e.Status, "starred": e.Starred, "changed_at": e.Changed, "published_at": time.Now(), "feed": feed})
		}
	}
	json.NewEncoder(w).Encode(integration.Object{"entries": entries, "total": len(ids)})
}

// WithFeeds has a feed entry as item 3 and the video that is item 2, both in Miniflux.
func WithFeeds(t *testing.T) (*Test, *Miniflux) {
	l := WithLists(t)
	start := time.Now().Add(-1000 * time.Hour)
	m := &Miniflux{Clock: start, Entries: map[int64]*Entry{
		2: {URL: "https://www.youtube.com/watch?v=video", Status: "unread", Changed: start},
		3: {URL: "https://example.com/entry", Status: "unread", Changed: start},
	}}
	server := httptest.NewServer(m)
	t.Cleanup(server.Close)
	l.SetMiniflux(server.URL)
	if err := l.Store.Save(t.Context(), store.Item{Source: "feed", ExternalID: "3", Title: "Entry", URL: "https://example.com/entry", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := l.Store.SetSetting(t.Context(), "miniflux-entry", "3"); err != nil {
		t.Fatal(err)
	}
	return l, m
}

// WithKept has a feed entry as item 3, and Karakeep holding its link and item 1's, which weren't added here.
func WithKept(t *testing.T) (*Test, *Miniflux) {
	l, m := WithFeeds(t)
	l.Karakeep.Bookmarks["one"] = "https://example.com/story"
	l.Karakeep.Bookmarks["entry"] = "https://example.com/entry"
	l.SyncAll(false)
	return l, m
}

// FeedOf is a channel's feed in Miniflux.
func FeedOf(channel, title string) integration.Object {
	return integration.Object{"feed_url": store.ChannelFeed + channel, "title": title}
}

// WithChannels has two channels of one title, one that was renamed and one with a title of its own,
// each with a video held from before channels were kept. The last has no entry left in Miniflux.
func WithChannels(t *testing.T) (*Test, *Miniflux) {
	l, m := WithFeeds(t)
	m.Feeds = []integration.Object{FeedOf("UCone", "Twins"), FeedOf("UCtwo", "Twins"), FeedOf("UCnew", "New Name"), FeedOf("UCown", "Own Title"), {"feed_url": "https://example.com/feed", "title": "A feed"}}
	for n, v := range []struct{ channel, title string }{{"UCone", "Twins"}, {"UCtwo", "Twins"}, {"UCnew", "Old Name"}, {"", "Own Title"}, {"", "Twins"}} {
		id := int64(10 + n)
		link := store.VideoURL(fmt.Sprint("v", id))
		if err := l.Store.Save(t.Context(), store.Item{Source: "youtube", ExternalID: Itoa(id), Title: fmt.Sprint("Video ", id), URL: link, Section: v.title, At: time.Now()}); err != nil {
			t.Fatal(err)
		}
		if v.channel != "" {
			m.Entries[id] = &Entry{URL: link, Status: "unread", Changed: m.Clock, Feed: FeedOf(v.channel, v.title)}
		}
	}
	l.Do(`UPDATE settings SET value = '14' WHERE name = 'miniflux-entry'`)
	return l, m
}
