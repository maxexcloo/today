package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	bookmarkOn     = `value="0" data-on="1" aria-pressed="true" title="Bookmark"`
	bookmarkOff    = `value="1" data-on="1" aria-pressed="false" title="Bookmark"`
	bookmarkPinned = `value="0" data-on="1" aria-pressed="true" title="Bookmarked, as a Karakeep List Holds It" aria-label="Bookmarked, as a Karakeep List Holds It" disabled`
)

// testKept has a feed entry as item 3, and Karakeep holding its link and item 1's, which weren't added here.
func testKept(t *testing.T) (listsTest, *testMiniflux) {
	l, m := testSync(t)
	l.karakeep.bookmarks["one"] = "https://example.com/story"
	l.karakeep.bookmarks["entry"] = "https://example.com/entry"
	l.syncAll(false)
	return l, m
}

// syncAll does what syncKarakeep does when everything is due.
func (t listsTest) syncAll(wantError bool) {
	t.Helper()
	var read time.Time
	failed := t.app.syncLists(t.Context(), "karakeep", karakeepLists{t.app}, &read)
	if err := t.app.readBookmarks(t.Context()); err != nil {
		failed = err
	}
	if err := t.app.syncBookmarks(t.Context()); err != nil {
		failed = err
	}
	if (failed != nil) != wantError {
		t.Fatalf("got %v", failed)
	}
}

func (t listsTest) mark(value string) {
	t.Helper()
	if code := t.post("/item/1/bookmark", url.Values{"value": {value}}); code != http.StatusSeeOther {
		t.Fatalf("got %d", code)
	}
}

// shows checks item 1's button wherever it is.
func (t listsTest) shows(want string) {
	t.Helper()
	for _, path := range []string{"/", "/item?id=1", "/search?q=story"} {
		page := t.page(path)
		if _, form, _ := strings.Cut(page, `action="/item/1/bookmark"`); !strings.Contains(strings.Split(form, "</form>")[0], want) {
			t.Errorf("%s: want %s, got %s", path, want, strings.Split(form, "</form>")[0])
		}
	}
}

func (t listsTest) holds(id string, want bool) {
	t.Helper()
	if _, held := t.karakeep.bookmarks[id]; held != want {
		t.Errorf("Karakeep has %v", t.karakeep.bookmarks)
	}
}

func testKeptPages(t *testing.T) (listsTest, *testMiniflux) {
	l, m := testKept(t)
	l.app.client = &http.Client{Transport: testWeb{
		"https://hn.algolia.com/api/v1/items/1": `{}`,
		"https://hn.algolia.com/api/v1/search":  `{"nbPages":1,"hits":[{"objectID":"90","title":"A distant story","url":"https://example.com/distant","created_at":"2015-01-02T03:04:05Z"}]}`,
	}}
	return l, m
}

func TestHeldBookmarkIsOnAndPressingItOffDeletesIt(t *testing.T) {
	l, _ := testKeptPages(t)
	l.shows(bookmarkOn)
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.AddCookie(&http.Cookie{Name: "view", Value: "list"})
	response := httptest.NewRecorder()
	l.app.handler().ServeHTTP(response, request)
	if page := response.Body.String(); !strings.Contains(page, `class="line `) || !strings.Contains(page, bookmarkOn) {
		t.Errorf("got %s", page)
	}
	l.mark("0")
	l.shows(bookmarkOff)
	if page := l.page("/bookmarked"); strings.Contains(page, "https://example.com/story") || !strings.Contains(page, "https://example.com/entry") {
		t.Errorf("got %s", page)
	}
	if found := l.find("story", "bookmarked"); len(found) != 0 {
		t.Errorf("search found %q", found)
	}
	l.holds("one", true)
	l.syncAll(false)
	l.holds("one", false)
	l.holds("entry", true)
	l.shows(bookmarkOff)
}

func TestHeldVideoIsOnInLater(t *testing.T) {
	l, _ := testKept(t)
	l.karakeep.bookmarks["video"] = videoURL("video")
	l.syncAll(false)
	l.later("2", "later")
	if page := l.page("/later"); !strings.Contains(page, bookmarkOn) {
		t.Errorf("got %s", page)
	}
}

func TestEntryThatIsNoItemCanBeTakenOff(t *testing.T) {
	l, _ := testKeptPages(t)
	l.karakeep.bookmarks["away"], l.karakeep.bookmarks["distant"] = "https://example.com/away", "https://example.com/distant"
	l.syncAll(false)
	// A story found on all of Hacker News isn't an item either.
	for path, link := range map[string]string{"/bookmarked": "https://example.com/away", "/search?in=hn-all&q=distant": "https://example.com/distant"} {
		if page := l.page(path); !strings.Contains(page, `name="url" value="`+link+`"`) || !strings.Contains(page, bookmarkOn) {
			t.Errorf("%s: got %s", path, page)
		}
		if code := l.post("/item/0/bookmark", url.Values{"source": {"hn"}, "url": {link}, "value": {"0"}}); code != http.StatusSeeOther {
			t.Errorf("got %d", code)
		}
	}
	if page := l.page("/bookmarked"); strings.Contains(page, "https://example.com/away") || strings.Contains(page, "https://example.com/distant") {
		t.Errorf("got %s", page)
	}
	l.syncAll(false)
	l.holds("away", false)
	l.holds("distant", false)
	l.holds("one", true)
}

func TestBookmarkInAListCannotBeTakenOff(t *testing.T) {
	for _, title := range []string{"mine", "shared"} {
		l, _ := testKeptPages(t)
		l.karakeep.lists[title] = []string{"one"}
		l.syncAll(false)
		l.shows(bookmarkPinned)
		if code := l.post("/item/1/bookmark", url.Values{"value": {"0"}}); code != http.StatusConflict {
			t.Errorf("got %d", code)
		}
		l.syncAll(false)
		l.holds("one", true)
		l.shows(bookmarkPinned)
	}
}

func TestSmartListDoesNotKeepABookmark(t *testing.T) {
	l, _ := testKeptPages(t)
	l.karakeep.lists["smart"] = []string{"one"}
	l.karakeep.broken = func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `{"lists":[]}`) } // It never names smart ones.
	l.syncAll(false)
	l.shows(bookmarkOn)
	l.mark("0")
	l.shows(bookmarkOff)
	if page := l.page("/bookmarked"); strings.Contains(page, "https://example.com/story") {
		t.Errorf("got %s", page)
	}
	if err := l.app.syncBookmarks(t.Context()); err != nil {
		t.Fatal(err)
	}
	l.holds("one", false)
	l.shows(bookmarkOff)
}

func TestListNotReadYetKeepsABookmark(t *testing.T) {
	l, _ := testKeptPages(t)
	l.mark("0")
	l.karakeep.lists["mine"] = []string{"one"}
	if err := l.app.syncBookmarks(t.Context()); err != nil {
		t.Fatal(err)
	}
	l.holds("one", true)
	l.shows(bookmarkOn)
	l.syncAll(false)
	l.shows(bookmarkPinned)
}

func TestNothingIsDeletedUnlessTheListsAreKnown(t *testing.T) {
	l, _ := testKeptPages(t)
	l.mark("0")
	for _, answer := range []struct {
		code int
		body string
	}{{500, ""}, {404, "Not found"}, {200, "<html>"}, {200, "{}"}, {200, `{"lists":null}`}} {
		l.karakeep.broken = func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(answer.code)
			fmt.Fprint(w, answer.body)
		}
		l.syncAll(true)
		l.holds("one", true)
		l.shows(bookmarkOff)
	}
	l.karakeep.broken, l.karakeep.down = nil, true
	l.syncAll(true)
	l.holds("one", true)
	l.karakeep.down = false
	l.syncAll(false)
	l.holds("one", false)
}

func TestUnstarringKeepsABookmarkNotAddedHere(t *testing.T) {
	l, m := testKept(t)
	l.feeds(false)
	star := func(starred bool) {
		t.Helper()
		m.change(3, func(e *testEntry) { e.starred = starred })
		l.feeds(false)
		l.syncAll(false)
		l.holds("entry", true)
	}
	star(true)
	star(false)
	// Nor once Bookmark was pressed off and on again.
	l.tell("/item/3/bookmark", "0")
	l.tell("/item/3/bookmark", "1")
	l.syncAll(false)
	star(false)
	// Nor when a star comes while a press off waits.
	l.tell("/item/3/bookmark", "0")
	star(true)
	star(false)
	l.tell("/item/3/bookmark", "0")
	l.syncAll(false)
	l.holds("entry", false)
}

func TestPressingOnAgainCancelsTheDeletion(t *testing.T) {
	l, _ := testKeptPages(t)
	l.mark("0")
	l.mark("1")
	l.shows(bookmarkOn)
	l.syncAll(false)
	l.holds("one", true)
	l.shows(bookmarkOn)

	// The press comes while Karakeep is asked for the lists.
	l.mark("0")
	l.karakeep.broken = func(w http.ResponseWriter, _ *http.Request) {
		l.mark("1")
		fmt.Fprint(w, `{"lists":[]}`)
	}
	l.syncAll(false)
	l.holds("one", true)
	l.shows(bookmarkOn)

	// Another item with the same link is bookmarked instead.
	l.karakeep.broken = nil
	l.do(`INSERT INTO items (source, external_id, title, url, discussion_url, section, points, comments, picture, at) SELECT 'link', 'same', title, url, '', '', 0, 0, '', at FROM items WHERE id = 1`)
	l.mark("0")
	l.post("/item/4/bookmark", url.Values{"value": {"1"}})
	l.syncAll(false)
	l.holds("one", true)
	l.shows(bookmarkOn)
	l.mark("0")
	l.shows(bookmarkOff)
	l.syncAll(false)
	l.holds("one", false)
}

func TestSimilarAddressIsNeverDeleted(t *testing.T) {
	l, _ := testKeptPages(t)
	l.karakeep.bookmarks["one"] += "/"
	l.syncAll(false)
	l.shows(bookmarkOff)
	l.mark("1") // Karakeep gives the similar one, so nothing is added.
	l.syncAll(false)
	l.syncAll(false)
	l.shows(bookmarkOn)
	l.mark("0")
	l.syncAll(false)
	l.holds("one", true)
	l.shows(bookmarkOff)
	if page := l.page("/bookmarked"); !strings.Contains(page, "https://example.com/story/") {
		t.Errorf("got %s", page)
	}
}

// Every kind of row that versions before this wrote, none of which has created = 2.
func TestUpgradeDeletesNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	l, _ := testKept(t)
	l.do(`INSERT INTO bookmarks (item_id, wanted, at, bookmark_id, created) VALUES (1, 0, 1, 'one', 0), (3, 1, 1, 'entry', 0), (4, 0, 1, '', 0), (5, 1, 1, 'added', 1)`)
	l.karakeep.bookmarks["added"] = "https://example.com/added"
	l.do(`INSERT INTO items (id, source, external_id, title, url, discussion_url, section, points, comments, picture, at)
		VALUES (4, 'link', '4', '', 'https://example.com/entry', '', '', 0, 0, '', 0), (5, 'link', '5', '', 'https://example.com/added', '', '', 0, 0, '', 0)`)
	l.do(`VACUUM INTO ?`, path)
	store, err := openStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.db.Close()
	l.app.store = store
	for range 3 {
		l.syncAll(false)
	}
	if len(l.karakeep.bookmarks) != 3 {
		t.Errorf("Karakeep has %v", l.karakeep.bookmarks)
	}
}

func TestSavedLinksHaveTheirSitesIcons(t *testing.T) {
	for link, want := range map[string]string{
		"https://news.ycombinator.com/item?id=70":           "hn",
		"https://news.ycombinator.com/newest":               "link",
		"https://old.reddit.com/r/Example/comments/abc1/a/": "reddit",
		"https://redd.it/abc1":                              "reddit",
		"https://notreddit.com/r/Example":                   "link",
		"https://youtu.be/video":                            "youtube",
		"https://www.youtube.com/watch?v=video":             "youtube",
		"https://example.com/page":                          "link",
	} {
		for _, i := range []item{{Source: "link", ID: 1, URL: link}, {Source: "feed", URL: link}} {
			if got := i.Kind(); got != want {
				t.Errorf("%+v: got %q", i, got)
			}
		}
		if got := (item{Source: "feed", ID: 1, URL: link}).Kind(); got != "feed" {
			t.Errorf("a feed's entry got %q", got)
		}
	}
}
