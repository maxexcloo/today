package main

import (
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

var pageTitle = regexp.MustCompile(`<title>(.*)</title>`)

// testAddresses has a Reddit post and a Hacker News story with comments, one read video in a
// playlist, and a playlist that isn't on YouTube yet.
func testAddresses(t *testing.T) (l listsTest, get func(path string) (int, string, string)) {
	l = testLists(t)
	redlib := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, "testdata/thread.html")
	}))
	t.Cleanup(redlib.Close)
	l.app.client = &http.Client{Transport: testWeb{"https://hn.algolia.com/api/v1/items/1": `{}`}}
	l.app.redlib = testRedlib
	l.app.redlib.client, l.app.redlib.url = redlib.Client(), redlib.URL
	if err := l.app.store.save(t.Context(),
		item{Source: "reddit", ExternalID: "abc1", Title: "A post", Section: "Example", DiscussionURL: "https://reddit.example/r/Example/comments/abc1/a_post/", At: time.Now()},
		item{Source: "reddit", ExternalID: "abc2", Title: "A profile's post", Section: "u_someone", DiscussionURL: "https://reddit.example/user/someone/comments/abc2/a_post/", At: time.Now()},
	); err != nil {
		t.Fatal(err)
	}
	l.youtube.entries["one"] = "video"
	l.sync(false)
	if err := l.app.store.exec(t.Context(), `INSERT INTO lists (id, service, title) VALUES (90, 'youtube', 'Unsent')`); err != nil {
		t.Fatal(err)
	}
	handler := l.app.handler()
	return l, func(path string) (int, string, string) {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		return response.Code, response.Header().Get("Location"), response.Body.String()
	}
}

func TestAddressesShowTheirPages(t *testing.T) {
	l, get := testAddresses(t)
	var karakeep, youtube string
	if err := l.app.store.db.QueryRow(`SELECT (SELECT id FROM lists WHERE service = 'karakeep' AND title = 'mine'), (SELECT id FROM lists WHERE service = 'youtube' AND title = 'mine')`).Scan(&karakeep, &youtube); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{
		"/":                                "Hacker News · Today",
		"/front?day=2026-01-31":            "Hacker News · Today",
		"/item?id=1":                       "A story",
		"/reddit?t=week":                   "Reddit · Today",
		"/r/example":                       "r/example · Today",
		"/r/example/":                      "r/example · Today",
		"/r/EXAMPLE/new":                   "r/EXAMPLE · Today",
		"/r/example/top/?t=week":           "r/example · Today",
		"/r/Example/comments/abc1/a_post/": "A post",
		"/r/Example/comments/abc1/a_post":  "A post",
		"/r/Example/comments/abc1/":        "A post",
		"/item/4":                          "A profile's post",
		"/youtube":                         "YouTube · Today",
		"/playlist?list=mine":              "mine · Today",
		"/lists/90":                        "Unsent · Today",
		"/feeds":                           "Feeds · Today",
		"/bookmarked":                      "Bookmarked · Today",
		"/later":                           "Later · Today",
		"/later/playlist":                  "Later · Today",
		"/lists/90/delete":                 "Delete Unsent · Today",
		"/lists/90/rename":                 "Rename Unsent · Today",
		"/lists/" + karakeep + "?sort=old": "mine · Today",
		"/search?q=story":                  "Search: story · Today",
	} {
		code, _, page := get(path)
		title := pageTitle.FindStringSubmatch(page)
		if code != http.StatusOK || title == nil || html.UnescapeString(title[1]) != want {
			t.Errorf("%s: got %d, %q", path, code, title)
		}
	}
	for path, want := range map[string]string{
		"/r/Example/comments/abc1":    "/r/Example/comments/abc1/",
		"/lists/" + youtube:           "/playlist?list=mine",
		"/playlist?list=behind-later": "/later/playlist",
	} {
		if code, location, _ := get(path); code < 300 || code >= 400 || location != want {
			t.Errorf("%s: got %d to %q", path, code, location)
		}
	}
	for path, original := range map[string]string{
		"/item?id=5":                       "https://news.ycombinator.com/item?id=5",
		"/r/other/comments/zzz9/a_thread/": "https://reddit.example/r/other/comments/zzz9/a_thread/",
		"/item":                            "",
		"/item?id=x":                       "",
		"/item/1":                          "",
		"/item/99":                         "",
		"/lists/99":                        "",
		"/playlist":                        "",
		"/playlist?list=other":             "",
		"/r/example/hot":                   "",
	} {
		if code, _, page := get(path); code != http.StatusNotFound || !strings.Contains(page, original) || original == "" && strings.Contains(page, "Original") {
			t.Errorf("%s: got %d %s", path, code, page)
		}
	}
	if items, err := l.app.store.items(t.Context(), "TRUE"); err != nil || len(items) != 4 {
		t.Errorf("holds %d items, %v", len(items), err)
	}
}

func TestViewsLinkToShortAddresses(t *testing.T) {
	playlist := &list{ID: 7, Service: "youtube", Remote: "PL_1"}
	for _, test := range []struct{ got, want string }{
		{view{Source: "hn", Sort: "top", Top: "10"}.With("unread", "1"), "/?sort=top&top=10&unread=1"},
		{view{Source: "hn"}.With("day", "2026-01-31"), "/front?day=2026-01-31"},
		{view{Source: "hn", Day: "2026-01-31", Top: "10"}.With("source", "youtube"), "/youtube?day=2026-01-31"},
		{view{Source: "reddit", Sort: "top"}.With("period", "week"), "/reddit?sort=top&t=week"},
		{view{Source: "reddit", Sort: "top", Period: "week"}.With("sub", "one"), "/r/one/top?t=week"},
		{view{Source: "reddit", Sub: "one"}.With("sort", "new"), "/r/one/new"},
		{view{Source: "reddit", Sub: "one", Sort: "new", Period: "week"}.With("sort", ""), "/r/one/top?t=week"},
		{view{Source: "reddit", Sub: "one", Sort: "new", Period: "week"}.With("source", "hn"), "/"},
		{view{Source: "list", List: playlist}.With("source", "reddit"), "/reddit"},
		{view{List: playlist, Sort: "old"}.address(), "/playlist?list=PL_1&sort=old"},
		{view{List: playlist, Sort: "new"}.address(), "/playlist?list=PL_1&sort=new"},
		{view{Source: "later", Sort: "new"}.address(), "/later"},
		{view{Source: "own", Sort: "new"}.address(), "/later/playlist"},
		{view{List: &list{ID: 7, Service: "youtube"}}.address(), "/lists/7"},
		{view{List: &list{ID: 8, Service: "karakeep"}, Sort: "old"}.address(), "/lists/8?sort=old"},
	} {
		if test.got != test.want {
			t.Errorf("got %s, want %s", test.got, test.want)
		}
	}
}

func TestPlaylistsDoNotOfferHideRead(t *testing.T) {
	_, get := testAddresses(t)
	if _, _, page := get("/playlist?list=mine"); strings.Contains(page, "Hide Read") || !strings.Contains(page, "A video") {
		t.Errorf("got %s", page)
	}
	if _, _, page := get("/youtube"); !strings.Contains(page, `href="/youtube?unread=1"`) {
		t.Error("YouTube has no Hide Read")
	}
}

func TestFormsReturnToTheirPage(t *testing.T) {
	l, _ := testAddresses(t)
	for from, want := range map[string]string{
		"http://example.com/r/Example/comments/abc1/a_post/": "/r/Example/comments/abc1/a_post/#1",
		"http://example.com/item?id=1":                       "/item?id=1#1",
		"https://elsewhere.example/r/one":                    "/#1",
	} {
		request := httptest.NewRequest(http.MethodPost, "/item/1/rating", strings.NewReader(url.Values{"value": {"1"}}.Encode()))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		request.Header.Set("Referer", from)
		response := httptest.NewRecorder()
		l.app.handler().ServeHTTP(response, request)
		if location := response.Header().Get("Location"); location != want {
			t.Errorf("from %s went to %q", from, location)
		}
	}
}

func TestEveryIconIsDrawn(t *testing.T) {
	l, get := testAddresses(t)
	if err := l.app.store.save(t.Context(),
		item{Source: "feed", ExternalID: "f", Title: "An entry", URL: "https://feed.example/one", At: time.Now()},
		item{Source: "link", ExternalID: "l", Title: "A saved link", URL: "https://link.example/one", At: time.Now()},
	); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/", "/reddit", "/youtube", "/feeds", "/bookmarked", "/later", "/playlist?list=mine", "/item?id=1", "/search?q=a"} {
		_, _, page := get(path)
		for _, used := range regexp.MustCompile(`<use href="#([^"]*)"`).FindAllStringSubmatch(page, -1) {
			if !strings.Contains(page, `<symbol id="`+used[1]+`"`) {
				t.Errorf("%s uses %q, which isn't drawn", path, used[1])
			}
		}
		if strings.Contains(page, "<title></title>") {
			t.Errorf("%s has a source icon without a name", path)
		}
	}
}
