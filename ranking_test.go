package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func ids(items []item) (ids []int64) {
	for _, i := range items {
		ids = append(ids, i.ID)
	}
	return ids
}

// testRanking has a store and a model that gives every new story 50, with the input of each request
// it was sent and the size of its prompt.
func testRanking(t *testing.T) (a *app, asked *[]ranking, sizes *[]int) {
	store, err := openStore(filepath.Join(t.TempDir(), "today.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.db.Close() })
	asked, sizes = &[]ranking{}, &[]int{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Messages []struct{ Content string } }
		json.NewDecoder(r.Body).Decode(&body)
		var input ranking
		if err := json.Unmarshal([]byte(body.Messages[1].Content), &input); err != nil {
			t.Error(err)
		}
		*asked = append(*asked, input)
		*sizes = append(*sizes, len(body.Messages[0].Content)+len(body.Messages[1].Content))
		var scores []map[string]any
		for _, s := range input.New {
			scores = append(scores, map[string]any{"id": s.ID, "score": 50})
		}
		reply, _ := json.Marshal(map[string]any{"scores": scores})
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": string(reply)}}}})
	}))
	t.Cleanup(server.Close)
	return &app{ai: &ai{client: server.Client(), url: server.URL}, store: store}, asked, sizes
}

func TestForYouSortsByScoreInBands(t *testing.T) {
	at := func(n int64) time.Time { return time.Unix(n, 0) }
	// Given newest first. Item 5 isn't scored, so it has 50.
	items := []item{
		{ID: 9, Section: "a", Points: 1, Score: 12, At: at(9)}, {ID: 8, Section: "a", Points: 2, Score: 71, At: at(8)},
		{ID: 7, Section: "a", Points: 3, Score: 100, At: at(7)}, {ID: 6, Section: "b", Points: 90, Score: 49, At: at(6)},
		{ID: 5, Section: "a", Points: 80, Score: 50, At: at(5)}, {ID: 4, Section: "a", Points: 70, Score: 59, At: at(4)},
		{ID: 3, Section: "b", Points: 5, Score: 58, At: at(3)}, {ID: 2, Section: "b", Points: 6, Score: 29, At: at(2)},
		{ID: 1, Section: "a", Points: 7, Score: 90, At: at(1)},
	}
	for _, test := range []struct {
		view             view
		likely, unlikely []int64
	}{
		{view{Source: "hn", Ranked: true}, []int64{7, 1, 8, 5, 4, 3, 6}, []int64{2, 9}},
		{view{Source: "youtube", Ranked: true}, []int64{7, 1, 8, 5, 4, 3, 6}, []int64{2, 9}},
		{view{Source: "feed", Ranked: true, Sort: "new"}, []int64{8, 7, 6, 5, 4, 3, 1}, []int64{9, 2}},
		// Balanced gives 6, 5, 4, 3, 1, 7 and 8, which each band keeps.
		{view{Source: "reddit", Ranked: true}, []int64{1, 7, 8, 5, 4, 3, 6}, []int64{2, 9}},
		{view{Source: "reddit", Ranked: true, Period: "week"}, []int64{1, 7, 8, 5, 4, 3, 6}, []int64{2, 9}},
		{view{Source: "reddit", Ranked: true, Sub: "a"}, []int64{1, 7, 8, 5, 4, 3, 6}, []int64{2, 9}},
		{view{Source: "reddit", Ranked: true, Sort: "balanced"}, []int64{6, 5, 4, 3, 1, 7, 8}, []int64{2, 9}},
		// Too few of a longer period are scored, so it keeps Balanced.
		{view{Source: "reddit", Ranked: true, Period: "month"}, []int64{6, 5, 4, 3, 1, 7, 8}, []int64{2, 9}},
		// The top is chosen by points, or by Balanced on Reddit, then sorted.
		{view{Source: "hn", Ranked: true, Top: "half"}, []int64{1, 5, 4, 6}, []int64{2}},
		{view{Source: "reddit", Ranked: true, Top: "half"}, []int64{1, 5, 4, 6}, []int64{2}},
		// Without a model, scores left from one do nothing.
		{view{Source: "hn"}, []int64{9, 8, 7, 6, 5, 4, 3, 2, 1}, nil},
		{view{Source: "youtube"}, []int64{9, 8, 7, 6, 5, 4, 3, 2, 1}, nil},
		{view{Source: "reddit"}, []int64{6, 5, 4, 2, 1, 3, 7, 8, 9}, nil},
		{view{Source: "reddit", Sub: "a"}, []int64{6, 5, 4, 1, 2, 3, 7, 8, 9}, nil},
	} {
		likely, unlikely := test.view.choose(items)
		if !slices.Equal(ids(likely), test.likely) || !slices.Equal(ids(unlikely), test.unlikely) {
			t.Errorf("%+v: got %v and %v", test.view, ids(likely), ids(unlikely))
		}
	}
}

var shownArticle = regexp.MustCompile(`<article id="(\d+)"|(Less Likely)`)

// Pressing anything on a story leaves it and the rest where they were.
func TestPressesMoveNothing(t *testing.T) {
	a, _, _ := testRanking(t)
	for n := range 12 {
		for _, source := range []string{"hn", "reddit"} {
			if err := a.store.save(t.Context(), item{Source: source, ExternalID: fmt.Sprint(n), Title: "A story", URL: fmt.Sprintf("https://%s.example/%d", source, n), Section: []string{"one", "two"}[n%2], Points: n * 7 % 12, At: midnight(time.Now())}); err != nil {
				t.Fatal(err)
			}
		}
	}
	// Three are left unscored.
	if err := a.store.exec(t.Context(), `INSERT INTO scores SELECT id, id * 37 % 101 FROM items WHERE id % 8 != 0`); err != nil {
		t.Fatal(err)
	}
	handler := a.handler()
	shown := func(path string) (order []string) {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		for _, found := range shownArticle.FindAllStringSubmatch(response.Body.String(), -1) {
			order = append(order, found[1]+found[2])
		}
		return order
	}
	paths := []string{"/", "/?sort=new", "/reddit", "/r/one", "/reddit?sort=balanced"}
	before := map[string][]string{}
	for _, path := range paths {
		if before[path] = shown(path); !slices.Contains(before[path], "Less Likely") {
			t.Fatalf("%s: got %v", path, before[path])
		}
	}
	hidden := shown("/reddit?unread=1")
	for id := 1; id <= 24; id++ {
		for _, press := range []string{`UPDATE items SET read = 1 WHERE id = ?`, `UPDATE items SET rating = 1 WHERE id = ?`, `UPDATE items SET rating = -1, watch = 'later' WHERE id = ?`,
			`INSERT INTO bookmarks (item_id, wanted, at) VALUES (?, 1, 1)`} {
			if err := a.store.exec(t.Context(), press, id); err != nil {
				t.Fatal(err)
			}
		}
		if id%6 != 0 {
			continue
		}
		for _, path := range paths {
			if got := shown(path); !slices.Equal(got, before[path]) {
				t.Errorf("%s after %d: got %v, want %v", path, id, got, before[path])
			}
		}
		// With read ones hidden, the rest keep their order.
		want := slices.DeleteFunc(slices.Clone(hidden), func(shown string) bool {
			n, err := strconv.Atoi(shown)
			return err == nil && n <= id
		})
		got := shown("/reddit?unread=1")
		unmarked := func(shown string) bool { return shown == "Less Likely" }
		if !slices.Equal(slices.DeleteFunc(got, unmarked), slices.DeleteFunc(want, unmarked)) {
			t.Errorf("unread after %d: got %v, want %v", id, got, want)
		}
	}
}

var sortLinks = regexp.MustCompile(`<a href="([^"]*)" (aria-current="true")?>(For You|Newest|Balanced|Most Points)</a>`)

func TestForYouIsFirstOnlyWithAModel(t *testing.T) {
	a, _, _ := testRanking(t)
	without := &app{store: a.store}
	for _, test := range []struct{ path, with, without string }{
		{"/", "[For You /] Newest /?sort=new Most Points /?sort=top", "[Newest /] Most Points /?sort=top"},
		{"/?sort=new", "For You / [Newest /?sort=new] Most Points /?sort=top", "[Newest /] Most Points /?sort=top"},
		{"/youtube", "[For You /youtube] Newest /youtube?sort=new", ""},
		{"/youtube?sort=new", "For You /youtube [Newest /youtube?sort=new]", ""},
		{"/feeds", "[For You /feeds] Newest /feeds?sort=new", ""},
		{"/reddit", "[For You /reddit] Balanced /reddit?sort=balanced Most Points /reddit?sort=top Newest /reddit?sort=new", "[Balanced /reddit] Most Points /reddit?sort=top Newest /reddit?sort=new"},
		{"/reddit?sort=balanced", "For You /reddit [Balanced /reddit?sort=balanced] Most Points /reddit?sort=top Newest /reddit?sort=new", "[Balanced /reddit] Most Points /reddit?sort=top Newest /reddit?sort=new"},
		{"/reddit?sort=balanced&t=year", "[Balanced /reddit?t=year] Most Points /reddit?sort=top&t=year Newest /reddit?sort=new&t=year", "[Balanced /reddit?t=year] Most Points /reddit?sort=top&t=year Newest /reddit?sort=new&t=year"},
		{"/r/x", "[For You /r/x] Most Points /r/x/top Newest /r/x/new", "[Most Points /r/x] Newest /r/x/new"},
		{"/r/x/new", "For You /r/x Most Points /r/x/top [Newest /r/x/new]", "Most Points /r/x [Newest /r/x/new]"},
		{"/r/x/top/", "For You /r/x [Most Points /r/x/top] Newest /r/x/new", "[Most Points /r/x] Newest /r/x/new"},
		{"/r/x/top?t=week", "For You /r/x?t=week [Most Points /r/x/top?t=week] Newest /r/x/new?t=week", "[Most Points /r/x/top?t=week] Newest /r/x/new?t=week"},
		{"/r/x/top?t=all", "[Most Points /r/x/top?t=all] Newest /r/x/new?t=all", "[Most Points /r/x/top?t=all] Newest /r/x/new?t=all"},
	} {
		for a, want := range map[*app]string{a: test.with, without: test.without} {
			response := httptest.NewRecorder()
			a.handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, test.path, nil))
			var got []string
			for _, link := range sortLinks.FindAllStringSubmatch(strings.ReplaceAll(response.Body.String(), "&amp;", "&"), -1) {
				label := link[3] + " " + link[1]
				if link[2] != "" {
					label = "[" + label + "]"
				}
				got = append(got, label)
			}
			if got := strings.Join(got, " "); got != want {
				t.Errorf("%s with a model %v: got %s", test.path, a.ai != nil, got)
			}
		}
	}
}

func TestScoringSendsASectionsHistory(t *testing.T) {
	a, asked, _ := testRanking(t)
	add := func(count int, source, section, title, change string) {
		t.Helper()
		for n := range count {
			if err := a.store.save(t.Context(), item{Source: source, ExternalID: title + fmt.Sprint(n), Title: fmt.Sprint(title, " ", n), Section: section, At: time.Now().Add(time.Duration(n-count) * time.Second)}); err != nil {
				t.Fatal(err)
			}
		}
		if err := a.store.exec(t.Context(), `UPDATE items SET `+change+` WHERE title LIKE ?`, title+" %"); err != nil {
			t.Fatal(err)
		}
	}
	add(10, "youtube", "Lamps", "Skipped", "read = 1")
	if err := a.store.exec(t.Context(), `INSERT INTO skipped SELECT id, 1 FROM items`); err != nil {
		t.Fatal(err)
	}
	// Each kind's older ones, from the section and from others, then enough to fill the examples.
	add(12, "youtube", "LAMPS", "Liked", "rating = 1")
	add(3, "youtube", "Lamps", "Disliked", "rating = -1")
	add(3, "reddit", "lamps", "Elsewhere", "rating = 1")
	add(3, "youtube", "Tides", "Other", "rating = 1")
	if err := a.store.exec(t.Context(), `UPDATE items SET at = at - 1000`); err != nil {
		t.Fatal(err)
	}
	add(maxExamples, "hn", "", "Story", "rating = 1")
	add(maxExamples-1, "hn", "", "Bad", "rating = -1")
	add(1, "youtube", "lamps", "New", "rating = 0")
	add(1, "hn", "", "Unread", "rating = 0")
	if err := a.updateScores(t.Context()); err != nil || len(*asked) != 1 {
		t.Fatalf("got %d requests, %v", len(*asked), err)
	}
	input := (*asked)[0]
	if len(input.New) != 2 || len(input.History) != 1 {
		t.Fatalf("got %+v and %+v", input.New, input.History)
	}
	var liked []string
	for n := range maxHistory {
		liked = append(liked, fmt.Sprint("Liked ", 11-n))
	}
	// The newest disliked is among the examples, so it isn't repeated.
	h := input.History[0]
	if h.Source != "youtube" || h.Section != "lamps" || len(h.Did) != 2 || !slices.Equal(h.Did["liked"], liked) || !slices.Equal(h.Did["disliked"], []string{"Disliked 1", "Disliked 0"}) {
		t.Errorf("got %+v", h)
	}
}

func TestPromptHasALimit(t *testing.T) {
	a, asked, sizes := testRanking(t)
	long := strings.Repeat("🐙", 400)
	var items []item
	for n := range 3000 {
		items = append(items, item{Source: "reddit", ExternalID: fmt.Sprint(n), Title: fmt.Sprint(n, " ", long), Section: fmt.Sprint(n%59, long), At: time.Now().Add(-time.Duration(n) * time.Second)})
	}
	if err := a.store.save(t.Context(), items...); err != nil {
		t.Fatal(err)
	}
	if err := a.store.exec(t.Context(), `UPDATE items SET rating = id % 3 - 1, read = 1 WHERE id > 60`); err != nil {
		t.Fatal(err)
	}
	check := func() {
		t.Helper()
		if err := a.updateScores(t.Context()); err != nil || len(*asked) != 2 {
			t.Fatalf("got %d requests, %v", len(*asked), err)
		}
		for n, size := range *sizes {
			if size > maxPrompt {
				t.Errorf("sent %d bytes", size)
			}
			if input := (*asked)[n]; len(input.Examples[0].Stories) == 0 || len(input.Examples[1].Stories) == 0 || len(input.History) == 0 {
				t.Errorf("sent no examples or history")
			}
		}
	}
	check()

	// Titles of a usual length fill it, with every example.
	*asked, *sizes = nil, nil
	if err := a.store.exec(t.Context(), `DELETE FROM scores; UPDATE items SET title = 'A made-up title of about the usual length, for post ' || external_id, section = 'section' || (id % 59)`); err != nil {
		t.Fatal(err)
	}
	check()
	first := (*asked)[0]
	if (*sizes)[0] < maxPrompt-500 || len(first.New) != batchSize || len(first.Examples[0].Stories) != maxExamples || len(first.History) < 40 {
		t.Errorf("sent %d bytes with %d sections", (*sizes)[0], len(first.History))
	}
}

func TestSourcesShareTheBatches(t *testing.T) {
	a, asked, _ := testRanking(t)
	var items []item
	add := func(source string, count int, age time.Duration) {
		for n := range count {
			items = append(items, item{Source: source, ExternalID: fmt.Sprint(n), Title: "A story", Section: fmt.Sprint("Section ", n%7), At: time.Now().Add(-age - time.Duration(n)*time.Second)})
		}
	}
	add("reddit", 1000, 0)
	add("hn", 90, 20*time.Hour)
	add("youtube", 30, 30*time.Hour)
	add("podcast", 20, 30*time.Hour)
	add("feed", 10, 40*time.Hour)
	if err := a.store.save(t.Context(), items...); err != nil {
		t.Fatal(err)
	}
	if err := a.store.save(t.Context(), item{Source: "link", ExternalID: "1", Title: "A link", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := a.store.exec(t.Context(), `INSERT INTO items (source, external_id, title, url, discussion_url, section, points, comments, picture, at, rating)
		SELECT 'hn', 'liked' || id, 'Liked', '', '', '', 0, 0, '', 0, 1 FROM items LIMIT 5`); err != nil {
		t.Fatal(err)
	}
	if err := a.updateScores(t.Context()); err != nil {
		t.Fatal(err)
	}
	got, sections := map[string]int{}, 0
	for _, input := range *asked {
		if len(input.New) != batchSize {
			t.Errorf("sent %d stories", len(input.New))
		}
		seen := map[string]bool{}
		for _, s := range input.New {
			got[s.Source]++
			seen[s.Source+s.Section] = true
		}
		sections += len(seen)
	}
	if want := map[string]int{"feed": 10, "hn": 70, "podcast": 20, "reddit": 70, "youtube": 30}; len(*asked) != maxBatches || fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("sent %v in %d requests", got, len(*asked))
	}
	if sections > 5*7+maxBatches {
		t.Errorf("sections were split between batches: %d", sections)
	}
	newest, err := a.store.items(t.Context(), "source = 'reddit' AND id IN (SELECT item_id FROM scores)")
	if err != nil || len(newest) != 70 || newest[69].ExternalID != "69" {
		t.Errorf("scored %d posts, %v", len(newest), err)
	}
}
