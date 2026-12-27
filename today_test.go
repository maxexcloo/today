package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/html"
)

var testRedlib = redlib{public: "https://reddit.example"}

func testPage(t *testing.T, name string) *html.Node {
	t.Helper()
	file, err := os.Open(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	page, err := html.Parse(file)
	if err != nil {
		t.Fatal(err)
	}
	return page
}

func TestRedlibPosts(t *testing.T) {
	posts := testRedlib.posts(testPage(t, "listing.html"))
	if len(posts) != 2 {
		t.Fatalf("got %d posts", len(posts))
	}
	first := item{
		Source: "reddit", ExternalID: "abc1", Title: "A title & more", URL: "https://example.com/story",
		DiscussionURL: "https://reddit.example/r/example/comments/abc1/a_title/", Section: "example",
		Points: 1356, Comments: 418, At: posts[0].At,
	}
	if posts[0] != first || !first.At.Equal(time.Date(2026, 12, 27, 3, 21, 22, 0, time.UTC)) {
		t.Errorf("got %+v", posts[0])
	}
	if posts[1].URL != posts[1].DiscussionURL || posts[1].Points != 0 || posts[1].Comments != 1 {
		t.Errorf("got %+v", posts[1])
	}
}

func TestRedlibThread(t *testing.T) {
	thread := testRedlib.thread(testPage(t, "thread.html"))
	if len(thread.Replies) != 2 || len(thread.Replies[0].Replies) != 1 || thread.Replies[0].Replies[0].Author != "two" {
		t.Fatalf("got %+v", thread.Replies)
	}
	body := string(thread.Body)
	if !strings.Contains(body, `href="https://reddit.example/r/other"`) || strings.Contains(body, "script") {
		t.Errorf("got %s", body)
	}
}

// Fetching an item again must not lose what the reader did with it.
func TestSaveKeepsReaderState(t *testing.T) {
	store, err := openStore(filepath.Join(t.TempDir(), "today.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.db.Close()
	seen := time.Unix(1000, 0)
	if err := store.save(t.Context(), item{Source: "hn", ExternalID: "1", Title: "Old", Points: 1, At: seen}); err != nil {
		t.Fatal(err)
	}
	if err := store.exec(t.Context(), `UPDATE items SET rating = 1, read = 1, watch = 'later'`); err != nil {
		t.Fatal(err)
	}
	if err := store.save(t.Context(), item{Source: "hn", ExternalID: "1", Title: "New", Points: 9, At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	i, err := store.item(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if i.Title != "New" || i.Points != 9 || !i.At.Equal(seen) || i.Rating != 1 || !i.Read || i.Watch != "later" {
		t.Errorf("got %+v", i)
	}
}

func TestChooseRanksEachSourceWithinItself(t *testing.T) {
	var items []item
	for n := range 30 {
		items = append(items,
			item{ID: int64(n + 1), Source: "hn", Points: n + 1},
			item{ID: int64(n + 101), Source: "reddit", Points: (n + 1) * 1000})
	}
	items = append(items, item{ID: 500, Source: "youtube"})
	count := map[string]int{}
	for _, i := range (view{Top: "10"}).choose(items) {
		count[i.Source]++
	}
	if count["hn"] != 10 || count["reddit"] != 10 || count["youtube"] != 1 {
		t.Errorf("got %v", count)
	}
	if got := (view{Source: "hn", Sort: "top"}).choose(items); len(got) != 30 || got[0].Points != 30 {
		t.Errorf("got %d items, first %+v", len(got), got[0])
	}
}
