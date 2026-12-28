package ai_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/integrations/ai"
	"github.com/maxexcloo/today/internal/store"
)

// testRanking has a store and a model that gives every new story 50, with the input of each request
// it was sent and the size of its prompt.
func testRanking(t *testing.T) (l *apptest.Test, asked *[]ai.Ranking, sizes *[]int) {
	l = apptest.New(t)
	asked, sizes = &[]ai.Ranking{}, &[]int{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Messages []struct{ Content string } }
		json.NewDecoder(r.Body).Decode(&body)
		var input ai.Ranking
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
	l.SetModel(server.URL)
	return l, asked, sizes
}

func TestExamplesUseTheStrongestSignal(t *testing.T) {
	l := apptest.New(t)
	for n := range 50 {
		if err := l.Store.Save(t.Context(), store.Item{Source: "hn", ExternalID: fmt.Sprint(n), Title: "A story", At: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.Exec(t.Context(), `UPDATE items SET read = id != 50, rating = CASE id WHEN 1 THEN -1 WHEN 2 THEN 1 ELSE 0 END,
		watch = CASE WHEN id IN (1, 3) THEN 'later' ELSE '' END`); err != nil {
		t.Fatal(err)
	}
	if err := l.Exec(t.Context(), `INSERT INTO bookmarks (item_id, wanted, at) VALUES (2, 1, 1), (4, 1, 1), (5, 0, 1)`); err != nil {
		t.Fatal(err)
	}
	// Item 6 is in a list the reader fills, and item 7 in a smart one.
	if err := l.Exec(t.Context(), `INSERT INTO lists (id, service, title, editable) VALUES (1, 'karakeep', 'Mine', 1), (2, 'karakeep', 'Smart', 0);
		UPDATE items SET url = id;
		INSERT INTO entries VALUES (1, 'a', '6', '', '', 0, 0), (2, 'b', '7', '', '', 0, 0)`); err != nil {
		t.Fatal(err)
	}
	acted, total, err := ai.Acted(l.App.AI, t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var counts []int
	for _, e := range ai.Rank(acted, nil).Examples {
		counts = append(counts, len(e.Stories))
	}
	if !slices.Equal(counts, []int{1, 1, 1, 1, 1, ai.MaxExamples}) || total != 49 {
		t.Errorf("got %v, %d in total", counts, total)
	}
}

func TestScoresIgnoreBadReplies(t *testing.T) {
	l := apptest.New(t)
	for n := range 8 {
		if err := l.Store.Save(t.Context(), store.Item{Source: "hn", ExternalID: fmt.Sprint(n), Title: "A story", At: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.Exec(t.Context(), `UPDATE items SET rating = 1 WHERE id <= 5`); err != nil {
		t.Fatal(err)
	}
	reply := "Sorry, I can't {do that}"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": reply}}}})
	}))
	defer server.Close()
	l.SetModel(server.URL)

	if err := l.App.AI.UpdateScores(t.Context()); err == nil {
		t.Error("a malformed reply succeeded")
	}
	if unlikely, err := l.Items(t.Context(), "id IN (SELECT item_id FROM scores)"); err != nil || len(unlikely) != 0 {
		t.Errorf("got %v, %v", unlikely, err)
	}

	reply = "```json\n" + `{"scores":[{"id":6,"score":10},{"id":7,"score":900},{"id":8},{"id":99,"score":10}]}` + "\n```"
	if err := l.App.AI.UpdateScores(t.Context()); err != nil {
		t.Fatal(err)
	}
	scored, err := l.Items(t.Context(), "id IN (SELECT item_id FROM scores)")
	if err != nil || len(scored) != 1 || scored[0].ID != 6 || scored[0].Score != 10 {
		t.Errorf("got %+v, %v", scored, err)
	}
}

func TestScoringSendsASectionsHistory(t *testing.T) {
	l, asked, _ := testRanking(t)
	add := func(count int, source, section, title, change string) {
		t.Helper()
		for n := range count {
			if err := l.Store.Save(t.Context(), store.Item{Source: source, ExternalID: title + fmt.Sprint(n), Title: fmt.Sprint(title, " ", n), Section: section, At: time.Now().Add(time.Duration(n-count) * time.Second)}); err != nil {
				t.Fatal(err)
			}
		}
		if err := l.Exec(t.Context(), `UPDATE items SET `+change+` WHERE title LIKE ?`, title+" %"); err != nil {
			t.Fatal(err)
		}
	}
	add(10, "youtube", "Lamps", "Skipped", "read = 1")
	if err := l.Exec(t.Context(), `INSERT INTO skipped SELECT id, 1 FROM items`); err != nil {
		t.Fatal(err)
	}
	// Each kind's older ones, from the section and from others, then enough to fill the examples.
	add(12, "youtube", "LAMPS", "Liked", "rating = 1")
	add(3, "youtube", "Lamps", "Disliked", "rating = -1")
	add(3, "reddit", "lamps", "Elsewhere", "rating = 1")
	add(3, "youtube", "Tides", "Other", "rating = 1")
	if err := l.Exec(t.Context(), `UPDATE items SET at = at - 1000`); err != nil {
		t.Fatal(err)
	}
	add(ai.MaxExamples, "hn", "", "Story", "rating = 1")
	add(ai.MaxExamples-1, "hn", "", "Bad", "rating = -1")
	add(1, "youtube", "lamps", "New", "rating = 0")
	add(1, "hn", "", "Unread", "rating = 0")
	if err := l.App.AI.UpdateScores(t.Context()); err != nil || len(*asked) != 1 {
		t.Fatalf("got %d requests, %v", len(*asked), err)
	}
	input := (*asked)[0]
	if len(input.New) != 2 || len(input.History) != 1 {
		t.Fatalf("got %+v and %+v", input.New, input.History)
	}
	var liked []string
	for n := range ai.MaxHistory {
		liked = append(liked, fmt.Sprint("Liked ", 11-n))
	}
	// The newest disliked is among the examples, so it isn't repeated.
	h := input.History[0]
	if h.Source != "youtube" || h.Section != "lamps" || len(h.Did) != 2 || !slices.Equal(h.Did["liked"], liked) || !slices.Equal(h.Did["disliked"], []string{"Disliked 1", "Disliked 0"}) {
		t.Errorf("got %+v", h)
	}
}

func TestPromptHasALimit(t *testing.T) {
	l, asked, sizes := testRanking(t)
	long := strings.Repeat("🐙", 400)
	var items []store.Item
	for n := range 3000 {
		items = append(items, store.Item{Source: "reddit", ExternalID: fmt.Sprint(n), Title: fmt.Sprint(n, " ", long), Section: fmt.Sprint(n%59, long), At: time.Now().Add(-time.Duration(n) * time.Second)})
	}
	if err := l.Store.Save(t.Context(), items...); err != nil {
		t.Fatal(err)
	}
	if err := l.Exec(t.Context(), `UPDATE items SET rating = id % 3 - 1, read = 1 WHERE id > 60`); err != nil {
		t.Fatal(err)
	}
	check := func() {
		t.Helper()
		if err := l.App.AI.UpdateScores(t.Context()); err != nil || len(*asked) != 2 {
			t.Fatalf("got %d requests, %v", len(*asked), err)
		}
		for n, size := range *sizes {
			if size > ai.MaxPrompt {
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
	if err := l.Exec(t.Context(), `DELETE FROM scores; UPDATE items SET title = 'A made-up title of about the usual length, for post ' || external_id, section = 'section' || (id % 59)`); err != nil {
		t.Fatal(err)
	}
	check()
	first := (*asked)[0]
	if (*sizes)[0] < ai.MaxPrompt-500 || len(first.New) != ai.BatchSize || len(first.Examples[0].Stories) != ai.MaxExamples || len(first.History) < 40 {
		t.Errorf("sent %d bytes with %d sections", (*sizes)[0], len(first.History))
	}
}

func TestSourcesShareTheBatches(t *testing.T) {
	l, asked, _ := testRanking(t)
	var items []store.Item
	add := func(source string, count int, age time.Duration) {
		for n := range count {
			items = append(items, store.Item{Source: source, ExternalID: fmt.Sprint(n), Title: "A story", Section: fmt.Sprint("Section ", n%7), At: time.Now().Add(-age - time.Duration(n)*time.Second)})
		}
	}
	add("reddit", 1000, 0)
	add("hn", 90, 20*time.Hour)
	add("youtube", 30, 30*time.Hour)
	add("podcast", 20, 30*time.Hour)
	add("feed", 10, 40*time.Hour)
	if err := l.Store.Save(t.Context(), items...); err != nil {
		t.Fatal(err)
	}
	if err := l.Store.Save(t.Context(), store.Item{Source: "link", ExternalID: "1", Title: "A link", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := l.Exec(t.Context(), `INSERT INTO items (source, external_id, title, url, discussion_url, section, points, comments, picture, at, rating)
		SELECT 'hn', 'liked' || id, 'Liked', '', '', '', 0, 0, '', 0, 1 FROM items LIMIT 5`); err != nil {
		t.Fatal(err)
	}
	if err := l.App.AI.UpdateScores(t.Context()); err != nil {
		t.Fatal(err)
	}
	got, sections := map[string]int{}, 0
	for _, input := range *asked {
		if len(input.New) != ai.BatchSize {
			t.Errorf("sent %d stories", len(input.New))
		}
		seen := map[string]bool{}
		for _, s := range input.New {
			got[s.Source]++
			seen[s.Source+s.Section] = true
		}
		sections += len(seen)
	}
	if want := map[string]int{"feed": 10, "hn": 70, "podcast": 20, "reddit": 70, "youtube": 30}; len(*asked) != ai.MaxBatches || fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("sent %v in %d requests", got, len(*asked))
	}
	if sections > 5*7+ai.MaxBatches {
		t.Errorf("sections were split between batches: %d", sections)
	}
	newest, err := l.Items(t.Context(), "source = 'reddit' AND id IN (SELECT item_id FROM scores)")
	if err != nil || len(newest) != 70 || newest[69].ExternalID != "69" {
		t.Errorf("scored %d posts, %v", len(newest), err)
	}
}

func TestRankingStopsWhenItIsOff(t *testing.T) {
	l, asked, _ := testRanking(t)
	for n := range 8 {
		if err := l.Store.Save(t.Context(), store.Item{Source: "hn", ExternalID: fmt.Sprint(n), Title: "A story", At: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	l.Do(`UPDATE items SET rating = 1 WHERE id <= 5`)
	p, err := l.Store.Preferences(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, on := range []bool{false, true} {
		p.Ranking = on
		if err := l.Store.SavePreferences(t.Context(), p); err != nil {
			t.Fatal(err)
		}
		if err := l.App.AI.UpdateScores(t.Context()); err != nil || (len(*asked) > 0) != on {
			t.Errorf("on %v: got %v after %d requests", on, err, len(*asked))
		}
		if offered := strings.Contains(l.Page("/"), ">For You<"); offered != on {
			t.Errorf("on %v: For You is offered %v", on, offered)
		}
	}
}
