package karakeep_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/config"
	"github.com/maxexcloo/today/internal/store"
)

const (
	bookmarkOn     = `value="0" data-on="1" aria-pressed="true" title="Save"`
	bookmarkOff    = `value="1" data-on="1" aria-pressed="false" title="Save"`
	bookmarkPinned = `value="0" data-on="1" aria-pressed="true" title="Saved, as a Karakeep List Holds It" aria-label="Saved, as a Karakeep List Holds It" disabled`
)

// shows checks item 1's button wherever it is.
func shows(t *apptest.Test, want string) {
	t.Helper()
	for _, path := range []string{"/hn", "/item?id=1", "/search?q=story"} {
		page := t.Page(path)
		if _, form, _ := strings.Cut(page, `action="/item/1/save"`); !strings.Contains(strings.Split(form, "</form>")[0], want) {
			t.Errorf("%s: want %s, got %s", path, want, strings.Split(form, "</form>")[0])
		}
	}
}

func testKeptPages(t *testing.T) (*apptest.Test, *apptest.Miniflux) {
	l, m := apptest.WithKept(t)
	l.Web = map[string]string{
		"https://hn.algolia.com/api/v1/items/1": `{}`,
		"https://hn.algolia.com/api/v1/search":  `{"nbPages":1,"hits":[{"objectID":"90","title":"A distant story","url":"https://example.com/distant","created_at":"2015-01-02T03:04:05Z"}]}`,
	}
	return l, m
}

func TestHeldBookmarkIsOnAndPressingItOffDeletesIt(t *testing.T) {
	l, _ := testKeptPages(t)
	shows(l, bookmarkOn)
	response := httptest.NewRecorder()
	l.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/hn", nil))
	if page := response.Body.String(); !strings.Contains(page, `class="line `) || !strings.Contains(page, bookmarkOn) {
		t.Errorf("got %s", page)
	}
	l.Mark("0")
	shows(l, bookmarkOff)
	if page := l.Page("/saved"); strings.Contains(page, "https://example.com/story") || !strings.Contains(page, "https://example.com/entry") {
		t.Errorf("got %s", page)
	}
	if found := l.Find("story", "saved"); len(found) != 0 {
		t.Errorf("search found %q", found)
	}
	l.Holds("one", true)
	l.SyncAll(false)
	l.Holds("one", false)
	l.Holds("entry", true)
	shows(l, bookmarkOff)
}

func TestHeldVideoHasNoSave(t *testing.T) {
	l, _ := apptest.WithKept(t)
	l.Karakeep.Bookmarks["video"] = store.VideoURL("video")
	l.SyncAll(false)
	l.Watch("2", "later")
	if page := l.Page("/queue"); !strings.Contains(page, `id="2"`) || strings.Contains(page, `/save"`) {
		t.Errorf("got %s", page)
	}
	if code := l.Post("/item/2/save", url.Values{"value": {"1"}}); code != http.StatusNotFound {
		t.Errorf("saving it gave %d", code)
	}
	l.SyncAll(false)
	l.Holds("video", true)
}

func TestEntryThatIsNoItemCanBeTakenOff(t *testing.T) {
	l, _ := testKeptPages(t)
	l.Karakeep.Bookmarks["away"], l.Karakeep.Bookmarks["distant"] = "https://example.com/away", "https://example.com/distant"
	l.SyncAll(false)
	// A story found on all of Hacker News isn't an item either.
	for path, link := range map[string]string{"/saved": "https://example.com/away", "/search?in=hn-all&q=distant": "https://example.com/distant"} {
		if page := l.Page(path); !strings.Contains(page, `name="url" value="`+link+`"`) || !strings.Contains(page, bookmarkOn) {
			t.Errorf("%s: got %s", path, page)
		}
		if code := l.Post("/item/0/save", url.Values{"source": {"hn"}, "url": {link}, "value": {"0"}}); code != http.StatusSeeOther {
			t.Errorf("got %d", code)
		}
	}
	if page := l.Page("/saved"); strings.Contains(page, "https://example.com/away") || strings.Contains(page, "https://example.com/distant") {
		t.Errorf("got %s", page)
	}
	l.SyncAll(false)
	l.Holds("away", false)
	l.Holds("distant", false)
	l.Holds("one", true)
}

func TestBookmarkInAListCannotBeTakenOff(t *testing.T) {
	for _, title := range []string{"mine", "shared"} {
		l, _ := testKeptPages(t)
		l.Karakeep.Lists[title] = []string{"one"}
		l.SyncAll(false)
		shows(l, bookmarkPinned)
		if code := l.Post("/item/1/save", url.Values{"value": {"0"}}); code != http.StatusConflict {
			t.Errorf("got %d", code)
		}
		l.SyncAll(false)
		l.Holds("one", true)
		shows(l, bookmarkPinned)
	}
}

func TestSmartListDoesNotKeepABookmark(t *testing.T) {
	l, _ := testKeptPages(t)
	l.Karakeep.Lists["smart"] = []string{"one"}
	l.Karakeep.Broken = func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `{"lists":[]}`) } // It never names smart ones.
	l.SyncAll(false)
	shows(l, bookmarkOn)
	l.Mark("0")
	shows(l, bookmarkOff)
	if page := l.Page("/saved"); strings.Contains(page, "https://example.com/story") {
		t.Errorf("got %s", page)
	}
	if err := l.App.Karakeep.SyncBookmarks(t.Context()); err != nil {
		t.Fatal(err)
	}
	l.Holds("one", false)
	shows(l, bookmarkOff)
}

func TestListNotReadYetKeepsABookmark(t *testing.T) {
	l, _ := testKeptPages(t)
	l.Mark("0")
	l.Karakeep.Lists["mine"] = []string{"one"}
	if err := l.App.Karakeep.SyncBookmarks(t.Context()); err != nil {
		t.Fatal(err)
	}
	l.Holds("one", true)
	shows(l, bookmarkOn)
	l.SyncAll(false)
	shows(l, bookmarkPinned)
}

func TestNothingIsDeletedUnlessTheListsAreKnown(t *testing.T) {
	l, _ := testKeptPages(t)
	l.Mark("0")
	for _, answer := range []struct {
		code int
		body string
	}{{500, ""}, {404, "Not found"}, {200, "<html>"}, {200, "{}"}, {200, `{"lists":null}`}} {
		l.Karakeep.Broken = func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(answer.code)
			fmt.Fprint(w, answer.body)
		}
		l.SyncAll(true)
		l.Holds("one", true)
		shows(l, bookmarkOff)
	}
	l.Karakeep.Broken, l.Karakeep.Down = nil, true
	l.SyncAll(true)
	l.Holds("one", true)
	l.Karakeep.Down = false
	l.SyncAll(false)
	l.Holds("one", false)
}

func TestUnstarringKeepsABookmarkNotAddedHere(t *testing.T) {
	l, m := apptest.WithKept(t)
	l.Feeds(false)
	star := func(starred bool) {
		t.Helper()
		m.Change(3, func(e *apptest.Entry) { e.Starred = starred })
		l.Feeds(false)
		l.SyncAll(false)
		l.Holds("entry", true)
	}
	star(true)
	star(false)
	// Nor once Save was pressed off and on again.
	l.Tell("/item/3/save", "0")
	l.Tell("/item/3/save", "1")
	l.SyncAll(false)
	star(false)
	// Nor when a star comes while a press off waits.
	l.Tell("/item/3/save", "0")
	star(true)
	star(false)
	l.Tell("/item/3/save", "0")
	l.SyncAll(false)
	l.Holds("entry", false)
}

func TestPressingOnAgainCancelsTheDeletion(t *testing.T) {
	l, _ := testKeptPages(t)
	l.Mark("0")
	l.Mark("1")
	shows(l, bookmarkOn)
	l.SyncAll(false)
	l.Holds("one", true)
	shows(l, bookmarkOn)

	// The press comes while Karakeep is asked for the lists.
	l.Mark("0")
	l.Karakeep.Broken = func(w http.ResponseWriter, _ *http.Request) {
		l.Mark("1")
		fmt.Fprint(w, `{"lists":[]}`)
	}
	l.SyncAll(false)
	l.Holds("one", true)
	shows(l, bookmarkOn)

	// Another item with the same link is bookmarked instead.
	l.Karakeep.Broken = nil
	l.Do(`INSERT INTO items (source, external_id, title, url, discussion_url, section, points, comments, picture, at) SELECT 'link', 'same', title, url, '', '', 0, 0, '', at FROM items WHERE id = 1`)
	l.Mark("0")
	l.Post("/item/4/save", url.Values{"value": {"1"}})
	l.SyncAll(false)
	l.Holds("one", true)
	shows(l, bookmarkOn)
	l.Mark("0")
	shows(l, bookmarkOff)
	l.SyncAll(false)
	l.Holds("one", false)
}

func TestSimilarAddressIsNeverDeleted(t *testing.T) {
	l, _ := testKeptPages(t)
	l.Karakeep.Bookmarks["one"] += "/"
	l.SyncAll(false)
	shows(l, bookmarkOff)
	l.Mark("1") // Karakeep gives the similar one, so nothing is added.
	l.SyncAll(false)
	l.SyncAll(false)
	shows(l, bookmarkOn)
	l.Mark("0")
	l.SyncAll(false)
	l.Holds("one", true)
	shows(l, bookmarkOff)
	if page := l.Page("/saved"); !strings.Contains(page, "https://example.com/story/") {
		t.Errorf("got %s", page)
	}
}

// Every kind of row that versions before this wrote, none of which has created = 2.
func TestUpgradeDeletesNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	l, _ := apptest.WithKept(t)
	l.Do(`INSERT INTO bookmarks (item_id, wanted, at, bookmark_id, created) VALUES (1, 0, 1, 'one', 0), (3, 1, 1, 'entry', 0), (4, 0, 1, '', 0), (5, 1, 1, 'added', 1)`)
	l.Karakeep.Bookmarks["added"] = "https://example.com/added"
	l.Do(`INSERT INTO items (id, source, external_id, title, url, discussion_url, section, points, comments, picture, at)
		VALUES (4, 'link', '4', '', 'https://example.com/entry', '', '', 0, 0, '', 0), (5, 'link', '5', '', 'https://example.com/added', '', '', 0, 0, '', 0)`)
	l.Do(`VACUUM INTO ?`, path)
	defer l.DB.Close()
	l.Open(path)
	for range 3 {
		l.SyncAll(false)
	}
	if len(l.Karakeep.Bookmarks) != 3 {
		t.Errorf("Karakeep has %v", l.Karakeep.Bookmarks)
	}
}

func TestBookmarkStaysWhileAListHoldsIt(t *testing.T) {
	l := apptest.WithLists(t)
	l.Sync(false)
	l.Press("add")
	l.Sync(false)
	if code := l.Post("/item/1/save", url.Values{"value": {"0"}}); code != http.StatusConflict {
		t.Errorf("got %d", code)
	}
	l.Sync(false)
	l.Expect(1)
	if i, _ := l.Store.Item(t.Context(), 1); i.Bookmarked == 0 || len(l.Karakeep.Bookmarks) != 1 {
		t.Errorf("got %+v and %v", i, l.Karakeep.Bookmarks)
	}
}

func TestBookmarks(t *testing.T) {
	const link = "https://example.com/story?a=1&b=2"
	setup := func(t *testing.T) (*apptest.Karakeep, *apptest.Test, func(id, value string), func(wantError bool)) {
		l := apptest.New(t)
		// Two sources have the same link.
		if err := l.Store.Save(t.Context(), store.Item{Source: "hn", ExternalID: "1", Title: "A story", URL: link, At: time.Now()},
			store.Item{Source: "feed", ExternalID: "1", Title: "A story", URL: link, At: time.Now()}); err != nil {
			t.Fatal(err)
		}
		fake := &apptest.Karakeep{Bookmarks: map[string]string{}}
		server := httptest.NewServer(fake)
		t.Cleanup(server.Close)
		l.Config.Karakeep = config.Service{Key: "key", URL: server.URL}
		l.Build()
		press := func(id, value string) {
			t.Helper()
			l.Presses("/item/"+id+"/save", url.Values{"value": {value}})
		}
		sync := func(wantError bool) {
			t.Helper()
			if err := l.App.Karakeep.SyncBookmarks(t.Context()); (err != nil) != wantError {
				t.Fatalf("got %v", err)
			}
		}
		return fake, l, press, sync
	}

	t.Run("added then deleted", func(t *testing.T) {
		fake, l, press, sync := setup(t)
		press("1", "1")
		sync(false)
		if items, err := l.Store.Saved(t.Context()); err != nil || len(items) != 1 || fake.Bookmarks["new"] != link {
			t.Errorf("got %v, %v and %v", items, err, fake.Bookmarks)
		}
		press("1", "0")
		sync(false)
		if items, err := l.Store.Saved(t.Context()); err != nil || len(items) != 0 || len(fake.Bookmarks) != 0 {
			t.Errorf("got %v, %v and %v", items, err, fake.Bookmarks)
		}
	})

	t.Run("already in Karakeep", func(t *testing.T) {
		fake, _, press, sync := setup(t)
		fake.Bookmarks["old"] = link
		press("1", "1")
		sync(false)
		press("1", "0")
		sync(false)
		if len(fake.Bookmarks) != 0 {
			t.Errorf("got %v", fake.Bookmarks)
		}
	})

	t.Run("deleted in Karakeep", func(t *testing.T) {
		fake, _, press, sync := setup(t)
		press("1", "1")
		sync(false)
		clear(fake.Bookmarks)
		press("1", "0")
		sync(false)
		press("1", "1")
		sync(false)
		if len(fake.Bookmarks) != 1 {
			t.Errorf("got %v", fake.Bookmarks)
		}
	})

	t.Run("shared by two items", func(t *testing.T) {
		fake, l, press, sync := setup(t)
		press("1", "1")
		sync(false)
		press("2", "1")
		sync(false)
		// As when the other loses its star in Miniflux.
		if err := l.Exec(t.Context(), `UPDATE bookmarks SET wanted = 0 WHERE item_id = 1`); err != nil {
			t.Fatal(err)
		}
		sync(false)
		if len(fake.Bookmarks) != 1 {
			t.Error("deleted while the other item needs it")
		}
		press("1", "0") // Save is on for both, so this takes it off both.
		sync(false)
		if len(fake.Bookmarks) != 0 {
			t.Errorf("got %v", fake.Bookmarks)
		}
	})

	t.Run("Karakeep is down", func(t *testing.T) {
		fake, l, press, sync := setup(t)
		fake.Down = true
		press("1", "1")
		sync(true)
		if items, _ := l.Store.Saved(t.Context()); len(items) != 1 {
			t.Error("the choice was lost")
		}
		press("1", "0")
		sync(false) // Nothing was added.
		press("1", "1")
		sync(true)
		fake.Down = false
		sync(false)
		if len(fake.Bookmarks) != 1 {
			t.Fatalf("got %v", fake.Bookmarks)
		}
		fake.Down = true
		press("1", "0")
		sync(true)
		fake.Down = false
		sync(false)
		if len(fake.Bookmarks) != 0 {
			t.Errorf("got %v", fake.Bookmarks)
		}
	})
}

func TestKarakeepBookmarksInNoList(t *testing.T) {
	l := apptest.WithLists(t)
	l.Karakeep.Bookmarks["away"] = "https://example.com/away"
	read := func(wantError bool) {
		t.Helper()
		if err := l.App.Karakeep.ReadBookmarks(t.Context()); (err != nil) != wantError {
			t.Fatalf("got %v", err)
		}
	}
	shown := func(want int) {
		t.Helper()
		if items, err := l.Store.Saved(t.Context()); err != nil || len(items) != want {
			t.Errorf("got %+v, %v", items, err)
		}
	}
	read(false)
	shown(1)
	if got := l.Find("away", "saved"); len(got) != 1 {
		t.Errorf("search found %q", got)
	}

	l.Post("/item/1/save", url.Values{"value": {"1"}})
	l.Sync(false)
	shown(2)
	l.Karakeep.Empty = true
	read(true)
	l.Karakeep.Empty, l.Karakeep.Down = false, true
	read(true)
	l.Karakeep.Down = false
	shown(2)

	// One missing from the answer but still there stays.
	if err := l.App.Karakeep.CheckGone(t.Context(), l.Item(1)); err != nil || l.Item(1).Bookmarked == 0 {
		t.Errorf("got %+v, %v", l.Item(1), err)
	}
	delete(l.Karakeep.Bookmarks, "new")
	read(false)
	l.Sync(false)
	shown(1)
	if l.Item(1).Bookmarked != 0 || len(l.Karakeep.Bookmarks) != 1 {
		t.Errorf("got %+v and %v", l.Item(1), l.Karakeep.Bookmarks)
	}

	// Pressing again after it was deleted there adds it again, and removing it here deletes only that.
	l.Post("/item/1/save", url.Values{"value": {"1"}})
	l.Sync(false)
	read(false)
	delete(l.Karakeep.Bookmarks, "new")
	l.Post("/item/1/save", url.Values{"value": {"0"}})
	l.Post("/item/1/save", url.Values{"value": {"1"}})
	read(false)
	l.Sync(false)
	shown(2)
	l.Post("/item/1/save", url.Values{"value": {"0"}})
	shown(1)
	l.Sync(false)
	shown(1)
	if len(l.Karakeep.Bookmarks) != 1 || l.Karakeep.Bookmarks["away"] == "" {
		t.Errorf("got %v", l.Karakeep.Bookmarks)
	}
}

func TestEndlessPagesAreAnError(t *testing.T) {
	l := apptest.New(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"bookmarks":[{"id":"one"}],"nextCursor":"again"}`)
	}))
	defer server.Close()
	l.Config.Karakeep = config.Service{Key: "key", URL: server.URL}
	l.Build()
	if entries, err := l.App.Karakeep.Entries(t.Context(), "one"); err == nil {
		t.Errorf("got %d entries", len(entries))
	}
}
