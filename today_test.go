package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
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

func TestSinkMovesUnlikelyItemsLowerWithoutLosingAny(t *testing.T) {
	items := []item{{ID: 1, Unlikely: true}, {ID: 2}, {ID: 3, Unlikely: true, Rating: 1}, {ID: 4, Unlikely: true}, {ID: 5, Unlikely: true, Watch: "later"}}
	sink(items)
	var order []int64
	for _, i := range items {
		order = append(order, i.ID)
	}
	if !slices.Equal(order, []int64{2, 3, 5, 1, 4}) {
		t.Errorf("got %v", order)
	}
}

func TestExamplesUseTheStrongestSignal(t *testing.T) {
	store, err := openStore(filepath.Join(t.TempDir(), "today.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.db.Close()
	for n := range 50 {
		if err := store.save(t.Context(), item{Source: "hn", ExternalID: fmt.Sprint(n), Title: "A story", At: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.exec(t.Context(), `UPDATE items SET read = id != 50, rating = CASE id WHEN 1 THEN -1 WHEN 2 THEN 1 ELSE 0 END,
		watch = CASE WHEN id IN (1, 3) THEN 'later' ELSE '' END`); err != nil {
		t.Fatal(err)
	}
	examples, total, err := (&app{store: store}).examples(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var counts []int
	for _, e := range examples {
		counts = append(counts, len(e.Stories))
	}
	if !slices.Equal(counts, []int{1, 1, 1, maxExamples}) || total != maxExamples+3 {
		t.Errorf("got %v, %d in total", counts, total)
	}
}

func TestScoresIgnoreBadReplies(t *testing.T) {
	store, err := openStore(filepath.Join(t.TempDir(), "today.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.db.Close()
	for n := range 8 {
		if err := store.save(t.Context(), item{Source: "hn", ExternalID: fmt.Sprint(n), Title: "A story", At: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.exec(t.Context(), `UPDATE items SET rating = 1 WHERE id <= 5`); err != nil {
		t.Fatal(err)
	}
	reply := "Sorry, I can't {do that}"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": reply}}}})
	}))
	defer server.Close()
	a := &app{ai: &ai{client: server.Client(), url: server.URL}, store: store}

	if err := a.updateScores(t.Context()); err == nil {
		t.Error("a malformed reply succeeded")
	}
	if unlikely, err := store.items(t.Context(), "id IN (SELECT item_id FROM scores)"); err != nil || len(unlikely) != 0 {
		t.Errorf("got %v, %v", unlikely, err)
	}

	reply = "```json\n" + `{"scores":[{"id":6,"score":10},{"id":7,"score":900},{"id":8},{"id":99,"score":10}]}` + "\n```"
	if err := a.updateScores(t.Context()); err != nil {
		t.Fatal(err)
	}
	scored, err := store.items(t.Context(), "id IN (SELECT item_id FROM scores)")
	if err != nil || len(scored) != 1 || scored[0].ID != 6 || !scored[0].Unlikely {
		t.Errorf("got %+v, %v", scored, err)
	}
}

func TestFeedsLeaveOutShorts(t *testing.T) {
	store, err := openStore(filepath.Join(t.TempDir(), "today.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.db.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.FormValue("after_entry_id") != "0" {
			fmt.Fprint(w, `{"entries":[]}`)
			return
		}
		fmt.Fprint(w, `{"entries":[
			{"id":1,"title":"A video","url":"https://www.youtube.com/watch?v=one","feed":{"title":"A channel"}},
			{"id":2,"title":"A Short","url":"https://www.youtube.com/shorts/two","feed":{"title":"A channel"}}]}`)
	}))
	defer server.Close()
	a := &app{miniflux: &miniflux{client: server.Client(), url: server.URL}, store: store}
	if err := a.updateFeeds(t.Context()); err != nil {
		t.Fatal(err)
	}
	items, err := store.items(t.Context(), "TRUE")
	if err != nil || len(items) != 1 || items[0].Title != "A video" {
		t.Errorf("got %+v, %v", items, err)
	}
	if last, _ := store.setting(t.Context(), "miniflux-entry"); last != "2" {
		t.Errorf("got %q as the last entry", last)
	}
}
