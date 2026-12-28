package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

// testWeb answers for the internet with made-up pages, by address without the query.
type testWeb map[string]string

func (w testWeb) RoundTrip(r *http.Request) (*http.Response, error) {
	address := *r.URL
	address.RawQuery = ""
	body, ok := w[address.String()]
	code := http.StatusOK
	if !ok {
		code = http.StatusNotFound
	}
	return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

func testSave(t *testing.T) listsTest {
	l := testLists(t)
	l.app.client = &http.Client{Transport: testWeb{
		"https://example.com/page": `<html><head><title>A &amp;
			page</title></head></html>`,
		"https://hacker-news.firebaseio.com/v0/item/70.json": `{"id":70,"type":"story","title":"An old story","url":"https://example.com/old","score":5,"descendants":2,"time":1200000000}`,
		"https://hacker-news.firebaseio.com/v0/item/71.json": `{"id":71,"type":"comment","text":"A comment","time":1200000000}`,
		"https://hn.algolia.com/api/v1/search": `{"nbPages":2,"hits":[
			{"objectID":"90","title":"A distant story","url":"https://example.com/distant","points":3,"num_comments":4,"created_at":"2015-01-02T03:04:05Z"},
			{"objectID":"1","title":"A story","url":"https://example.com/story","points":3,"num_comments":4,"created_at":"2015-01-02T03:04:05Z"},
			{"objectID":"91","title":"Ask: a question","points":3,"num_comments":4,"created_at":"2015-01-02T03:04:05Z"}]}`,
	}}
	l.sync(false)
	return l
}

func TestSaveLinks(t *testing.T) {
	for _, test := range []struct {
		name, address string
		want          item
		sent          string // The title Karakeep gets.
	}{
		{"a page", " https://example.com/page ", item{Source: "link", Title: "A & page", URL: "https://example.com/page", Section: "example.com"}, "A & page"},
		{"a page that doesn't load", "https://example.com/gone", item{Source: "link", Title: "https://example.com/gone", URL: "https://example.com/gone", Section: "example.com"}, ""},
		{"a story held here", "https://example.com/story", item{Source: "hn", Title: "A story", URL: "https://example.com/story"}, "A story"},
		{"a thread", "http://news.ycombinator.com/item?id=70&p=2#71", item{Source: "hn", Title: "An old story", URL: "https://example.com/old"}, "An old story"},
		{"a comment", "https://news.ycombinator.com/item?id=71", item{Source: "link", Title: "https://news.ycombinator.com/item?id=71", URL: "https://news.ycombinator.com/item?id=71", Section: "news.ycombinator.com"}, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			l := testSave(t)
			for range 2 {
				if code := l.post("/save", url.Values{"url": {test.address}}); code != http.StatusSeeOther {
					t.Fatalf("got %d", code)
				}
				l.sync(false)
			}
			items, err := l.app.bookmarked(t.Context())
			if err != nil || len(items) != 1 {
				t.Fatalf("got %+v, %v", items, err)
			}
			got := items[0]
			if got.Source != test.want.Source || got.Title != test.want.Title || got.URL != test.want.URL || got.Section != test.want.Section {
				t.Errorf("got %+v", got)
			}
			if test.name == "a thread" && got.At.Unix() != 1200000000 {
				t.Errorf("dated %v", got.At)
			}
			if !slices.Equal(l.karakeep.titles, []string{test.sent}) || l.karakeep.bookmarks["new"] != test.want.URL {
				t.Errorf("sent %q and %v", l.karakeep.titles, l.karakeep.bookmarks)
			}
			if found := l.find(domain(got.URL), "bookmarked"); len(found) != 1 {
				t.Errorf("search found %q", found)
			}
		})
	}
}

func TestSaveLinkIntoList(t *testing.T) {
	l := testSave(t)
	mine, err := l.app.store.lists(t.Context(), "service = 'karakeep' AND title = 'mine'")
	if err != nil || len(mine) != 1 {
		t.Fatalf("got %v, %v", mine, err)
	}
	if code := l.post("/save", url.Values{"url": {"https://example.com/page"}, "list": {itoa(mine[0].ID)}}); code != http.StatusSeeOther {
		t.Fatalf("got %d", code)
	}
	l.sync(false)
	if len(l.karakeep.lists["mine"]) != 1 {
		t.Errorf("got %v", l.karakeep.lists)
	}
	if code := l.post("/save", url.Values{"url": {"https://example.com/other"}, "list": {itoa(l.list("smart").ID)}}); code != http.StatusNotFound {
		t.Errorf("a read-only list gave %d", code)
	}
}

func TestSaveRefusesBadAddresses(t *testing.T) {
	l := testSave(t)
	for _, address := range []string{"", "example.com", "javascript:alert(1)", "ftp://example.com/file", "https://", "https://:80/"} {
		if code := l.post("/save", url.Values{"url": {address}}); code != http.StatusBadRequest {
			t.Errorf("%q gave %d", address, code)
		}
	}
}

func TestSearchingAllOfHackerNewsStoresNothing(t *testing.T) {
	l := testSave(t)
	if got := l.find("story", allHackerNews); !slices.Equal(got, []string{"A distant story", "A story", "Ask: a question"}) {
		t.Errorf("got %q", got)
	}
	if items, err := l.app.store.items(t.Context(), "TRUE"); err != nil || len(items) != 2 {
		t.Errorf("holds %+v, %v", items, err)
	}
	// Other searches ask nobody.
	l.app.client = &http.Client{Timeout: time.Nanosecond}
	if got := l.find("story", ""); !slices.Equal(got, []string{"A story"}) {
		t.Errorf("got %q", got)
	}
}

func TestSavedIsSorted(t *testing.T) {
	l := testSave(t)
	mine, err := l.app.store.lists(t.Context(), "service = 'karakeep' AND title = 'mine'")
	if err != nil || len(mine) != 1 {
		t.Fatalf("got %v, %v", mine, err)
	}
	// They were added in this order, which isn't that of when they were posted.
	for n, title := range []string{"banana", "Cherry", "apple"} {
		i := item{Source: "hn", ExternalID: title, Title: title, URL: "https://example.com/" + title, At: time.Now().Add(-time.Duration(n) * time.Hour)}
		if i, err = l.app.keep(t.Context(), i); err != nil {
			t.Fatal(err)
		}
		if err := l.app.store.exec(t.Context(), `INSERT INTO bookmarks (item_id, wanted, at) VALUES (?, 1, ?)`, i.ID, (n+1)*1000); err != nil {
			t.Fatal(err)
		}
		if err := l.app.store.exec(t.Context(), `INSERT INTO entries (list_id, key, url, title, section, at, position) VALUES (?, ?, ?, ?, '', ?, ?)`,
			mine[0].ID, title, i.URL, title, n+1, 3-n); err != nil {
			t.Fatal(err)
		}
	}
	for _, place := range []string{"/bookmarked", "/lists/" + itoa(mine[0].ID)} {
		for sort, want := range map[string][]string{
			"":      {"apple", "Cherry", "banana"},
			"old":   {"banana", "Cherry", "apple"},
			"title": {"apple", "banana", "Cherry"},
		} {
			response := httptest.NewRecorder()
			l.app.handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, place+"?sort="+sort, nil))
			var got []string
			for _, found := range cardTitle.FindAllStringSubmatch(response.Body.String(), -1) {
				got = append(got, found[1])
			}
			if !slices.Equal(got, want) {
				t.Errorf("%s by %q: got %q", place, sort, got)
			}
		}
	}
}

func TestSavedThreadShowsItsComments(t *testing.T) {
	l := testSave(t)
	const thread = "https://news.ycombinator.com/item?id=70"
	l.app.client.Transport.(testWeb)["https://hn.algolia.com/api/v1/items/70"] = `{"url":"https://example.com/old","children":[{"author":"someone","text":"A made-up reply"}]}`
	l.karakeep.bookmarks["thread"], l.karakeep.lists["mine"] = thread, []string{"thread"}
	l.sync(false)
	l.do(`UPDATE entries SET title = 'An old story | Hacker News'`)
	if page := l.page("/bookmarked"); !strings.Contains(page, `href="/item?id=70"`) || !strings.Contains(page, ">An old story</a>") {
		t.Errorf("got %s", page)
	}
	if n := l.count(`SELECT COUNT(*) FROM items`); n != 2 {
		t.Errorf("listing it made %d items", n)
	}
	page := l.page("/item?id=70")
	if !strings.Contains(page, "A made-up reply") || !strings.Contains(page, `<a href="https://example.com/old" target="_blank" rel="noopener noreferrer">An old story</a>`) || strings.Contains(page, "| Hacker News") {
		t.Errorf("got %s", page)
	}
	if i := l.item(3); i.URL != thread || i.Title != "An old story | Hacker News" || !i.Read {
		t.Errorf("got %+v", i)
	}
	if page := l.page("/item?id=7"); !strings.Contains(page, "Not Found") {
		t.Errorf("got %s", page)
	}
}
