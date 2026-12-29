package ai_test

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/integrations/ai"
	"github.com/maxexcloo/today/internal/store"
)

// model is a made-up one, with what it was sent.
type model struct {
	asked  []ai.Ranking
	inputs []string
	sizes  []int
	reply  func(input string) string // answer without one.
	status int                       // An answer other than success, which quotes the prompt.
}

func (m *model) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body struct{ Messages []struct{ Content string } }
	json.NewDecoder(r.Body).Decode(&body)
	input := body.Messages[1].Content
	var asked ai.Ranking
	json.Unmarshal([]byte(input), &asked)
	m.asked, m.inputs, m.sizes = append(m.asked, asked), append(m.inputs, input), append(m.sizes, len(body.Messages[0].Content)+len(input))
	if m.status != 0 {
		w.WriteHeader(m.status)
		fmt.Fprint(w, r.Header.Get("Authorization"), input)
		return
	}
	reply := answer
	if m.reply != nil {
		reply = m.reply
	}
	json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": reply(input)}}}})
}

func testModel(t *testing.T) (*apptest.Test, *model) {
	l, m := apptest.New(t), &model{}
	server := httptest.NewServer(m)
	t.Cleanup(server.Close)
	l.SetModel(server.URL)
	return l, m
}

// add saves stories called by a name and a number, a second apart with the first the newest, and changes them.
func add(l *apptest.Test, count int, source, section, name string, age time.Duration, change string) {
	l.Helper()
	var items []store.Item
	for n := range count {
		items = append(items, store.Item{Source: source, ExternalID: fmt.Sprint(name, n), Title: fmt.Sprint(name, " ", n), Section: section, At: time.Now().Add(-age - time.Duration(n)*time.Second)})
	}
	if err := l.Store.Save(l.Context(), items...); err != nil {
		l.Fatal(err)
	}
	if change != "" {
		l.Do(`UPDATE items SET `+change+` WHERE title LIKE ?`, name+" %")
	}
}

func scores(l *apptest.Test) int { return l.Count(`SELECT count(*) FROM scores`) }

func flat(places map[string][]string) []string {
	return slices.Concat(slices.Collect(maps.Values(places))...)
}

func TestExamplesUseTheStrongestSignal(t *testing.T) {
	l := apptest.New(t)
	add(l, 50, "hn", "", "Story", 0, "read = 1")
	l.Do(`UPDATE items SET rating = CASE id WHEN 1 THEN -1 WHEN 2 THEN 1 WHEN 8 THEN 1 ELSE 0 END, watch = CASE WHEN id IN (1, 3) THEN 'later' ELSE '' END, url = id`)
	l.Do(`INSERT INTO bookmarks (item_id, wanted, at) VALUES (2, 1, 1), (4, 1, 1), (5, 0, 1)`)
	// Item 6 is in a list the reader fills, and item 7 in a smart one.
	l.Do(`INSERT INTO lists (id, service, title, editable) VALUES (1, 'karakeep', 'Mine', 1), (2, 'karakeep', 'Smart', 0)`)
	l.Do(`INSERT INTO entries VALUES (1, 'a', '6', '', '', 0, 0), (2, 'b', '7', '', '', 0, 0)`)
	l.Do(`INSERT INTO skipped VALUES (8, 0), (9, 0), (10, 0)`)
	l.Do(`UPDATE items SET read = 0 WHERE id = 11`)
	acted, err := ai.Acted(l.App.AI, t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var counts []int
	for _, items := range acted {
		counts = append(counts, len(items))
	}
	// Disliked, saved, liked, opened and passed over.
	if want := []int{1, 4, 1, 41, 2}; !slices.Equal(counts, want) {
		t.Errorf("got %v, want %v", counts, want)
	}
}

func TestExamplesAreTheNewestAndTheLikest(t *testing.T) {
	l, m := testModel(t)
	const old, recent = 200 * 24 * time.Hour, 72 * time.Hour
	l.Store.Save(t.Context(),
		store.Item{Source: "hn", ExternalID: "word", Title: "Restoring a brass astrolabe", URL: "https://one.example/a", At: time.Now().Add(-old)},
		store.Item{Source: "hn", ExternalID: "site", Title: "Nothing in common", URL: "https://astronomy.example/b", At: time.Now().Add(-old)},
		store.Item{Source: "reddit", ExternalID: "section", Title: "Some other thing", Section: "LAMPS", At: time.Now().Add(-old)},
		store.Item{Source: "hn", ExternalID: "unlike", Title: "Wholly unrelated", URL: "https://two.example/c", At: time.Now().Add(-old)})
	l.Do(`UPDATE items SET rating = 1`)
	// Many likes brought in at once, newer than those from elsewhere.
	add(l, 200, "hn", "", "Imported", recent, "rating = 1")
	add(l, 20, "reddit", "tides", "Voted", recent+time.Hour, "rating = 1")
	add(l, 5, "reddit", "tides", "Passed", recent, "read = 1")
	l.Do(`INSERT INTO skipped SELECT id, 0 FROM items WHERE read = 1`)
	l.Store.Save(t.Context(),
		store.Item{Source: "hn", ExternalID: "new", Title: "An  astrolabe & <map>", URL: "https://www.astronomy.example/d", Points: 12, Comments: 3, At: time.Now()},
		store.Item{Source: "reddit", ExternalID: "post", Title: "A post", Section: "lamps", At: time.Now()})
	if err := l.App.AI.UpdateScores(t.Context()); err != nil || len(m.asked) != 1 {
		t.Fatalf("got %d requests, %v", len(m.asked), err)
	}
	input := m.asked[0]
	similar := input.Similar[store.Liked]
	if got := fmt.Sprint(similar["hn"], similar["reddit/lamps"]); !strings.Contains(got, "Restoring a brass astrolabe (one.example)") || !strings.Contains(got, "Nothing in common (astronomy.example)") || !strings.Contains(got, "Some other thing") {
		t.Errorf("the likest are %s", got)
	}
	if strings.Contains(m.inputs[0], "Wholly unrelated") {
		t.Error("sent an old story like none of the new ones")
	}
	newest := input.Examples[store.Liked]
	if len(newest["hn"]) != 6 || len(newest["reddit/tides"]) != 6 || newest["hn"][0] != "Imported 0" {
		t.Errorf("the newest are %v", newest)
	}
	if len(flat(input.Examples[store.Passed])) != 5 {
		t.Errorf("sent %v as passed over", input.Examples[store.Passed])
	}
	if want := `"new":{"hn":[[1,"An astrolabe & <map> (astronomy.example)",12,3]],"reddit/lamps":[[2,"A post"]]}`; !strings.Contains(m.inputs[0], want) {
		t.Errorf("sent %s", m.inputs[0])
	}
}

func TestBatchesStartTheSameAndRepeatNothing(t *testing.T) {
	l, m := testModel(t)
	add(l, 30, "reddit", "lamps", "Liked", 72*time.Hour, "rating = 1")
	add(l, 30, "reddit", "tides", "Disliked", 72*time.Hour, "rating = -1")
	add(l, 100, "reddit", "lamps", "Lamp", 0, "")
	add(l, 50, "reddit", "tides", "Tide", 0, "")
	if err := l.App.AI.UpdateScores(t.Context()); err != nil || len(m.asked) != 3 {
		t.Fatalf("got %d requests, %v", len(m.asked), err)
	}
	for n, input := range m.inputs {
		start, _, _ := strings.Cut(input, `"similar"`)
		if first, _, _ := strings.Cut(m.inputs[0], `"similar"`); start != first {
			t.Error("the batches start differently")
		}
		sent := map[string]bool{}
		for _, kinds := range []map[store.Signal]map[string][]string{m.asked[n].Examples, m.asked[n].Similar} {
			for _, places := range kinds {
				for _, title := range flat(places) {
					if sent[title] {
						t.Errorf("sent %q twice", title)
					}
					sent[title] = true
				}
			}
		}
	}
}

func TestScoresAreReadOneByOne(t *testing.T) {
	batch := []store.Item{{ID: 60}, {ID: 70}, {ID: 80}}
	for reply, want := range map[string]map[int64]int{
		"```json\n{\"scores\": {\"1\": 10, \"2\": 0,\n\"3\": 100}}\n```": {60: 10, 70: 0, 80: 100},
		`{"scores":{"1":10,"2":900,"3":-4,"4":50,"0":50,"70":50}}`:       {60: 10},
		`{"scores":{"1":10,"2":5.5,"3":"high"}}`:                         {60: 10},
		`{"scores":{"1":10,"2":8`:                                        {60: 10}, // It may have been 80.
		"Sorry, I can't {do that}":                                       {},
		"":                                                               {},
	} {
		if got := ai.ParseScores(reply, batch); !maps.Equal(got, want) {
			t.Errorf("%s: got %v, want %v", reply, got, want)
		}
	}
}

func TestStoriesLeftOutAreAskedAboutAgain(t *testing.T) {
	l, m := testModel(t)
	add(l, 5, "hn", "", "Liked", 72*time.Hour, "rating = 1")
	add(l, 30, "hn", "", "New", 0, "")
	m.reply = func(input string) string {
		if len(m.asked) == 1 {
			return `{"scores":{"1":10,"2":20,"3":3`
		}
		return answer(input)
	}
	if err := l.App.AI.UpdateScores(t.Context()); err != nil || len(m.asked) != 2 || len(m.asked[1].New["hn"]) != 28 || scores(l) != 30 {
		t.Errorf("got %d scores in %d requests, %v", scores(l), len(m.asked), err)
	}

	// One that is never scored is asked about twice, says so, and then waits.
	add(l, 3, "hn", "", "Newer", 0, "")
	m.asked, m.reply = nil, func(string) string { return `{"scores":{"1":10}}` }
	l.App.AI.SyncNow()
	err := l.App.AI.UpdateScores(t.Context())
	if err == nil || integration.Explain(err) != "1 of 3 stories weren't scored" || len(m.asked) != 2 || scores(l) != 32 {
		t.Errorf("got %d scores in %d requests, %v", scores(l), len(m.asked), err)
	}
	if err := l.App.AI.UpdateScores(t.Context()); err != nil || len(m.asked) != 2 {
		t.Errorf("asked %d times, %v", len(m.asked), err)
	}
	m.reply = nil
	ai.Elapse(l.App.AI, time.Hour)
	if err := l.App.AI.UpdateScores(t.Context()); err != nil || len(m.asked) != 3 || scores(l) != 33 {
		t.Errorf("got %d scores in %d requests, %v", scores(l), len(m.asked), err)
	}
}

func TestRequestsHaveALimitWhenRepliesAreBad(t *testing.T) {
	l, m := testModel(t)
	add(l, 5, "hn", "", "Liked", 72*time.Hour, "rating = 1")
	add(l, 150, "hn", "", "New", 0, "")
	m.reply = func(string) string { return "Sorry" }
	if err := l.App.AI.UpdateScores(t.Context()); err == nil || len(m.asked) != ai.MaxBatches || scores(l) != 0 {
		t.Errorf("got %d scores in %d requests, %v", scores(l), len(m.asked), err)
	}
	// A failed request isn't made again at once, but the next update makes it.
	m.asked, m.status = nil, http.StatusInternalServerError
	for want := range 2 {
		err := l.App.AI.UpdateScores(t.Context())
		if len(m.asked) != 3*(want+1) || integration.Explain(err) != "150 of 150 stories weren't scored; answered 500 Internal Server Error" {
			t.Errorf("got %d requests, %v", len(m.asked), err)
		}
	}
}

func TestErrorsHoldNoKeyOrReply(t *testing.T) {
	l, m := testModel(t)
	l.Config.OpenAI.Key = "hidden-key"
	l.Build()
	add(l, 5, "hn", "", "Hidden", 72*time.Hour, "rating = 1")
	for n := range 6 {
		add(l, 1, "hn", "", fmt.Sprint("Hidden", n, " astrolabe", n, " telescope", n), 0, "")
	}
	l.Do(`INSERT INTO scores SELECT id, 90 FROM items WHERE rating = 0`)
	add(l, 1, "hn", "", "Hidden unscored", 0, "")
	thread := integration.Thread{Replies: []integration.Comment{{Body: "Hidden comment"}}}
	asks := map[string]func(context.Context) error{
		"briefing": l.App.AI.UpdateBriefing,
		"ranking":  l.App.AI.UpdateScores,
		"summary": func(ctx context.Context) error {
			_, err := l.App.AI.Summarise(ctx, store.Item{ID: 1, Title: "Hidden"}, thread)
			return err
		},
	}
	check := func(name string, ask func(context.Context) error) {
		t.Helper()
		l.App.AI.SyncNow()
		if err := ask(t.Context()); err == nil || strings.Contains(strings.ToLower(err.Error()), "hidden") {
			t.Errorf("%s: got %v", name, err)
		}
	}
	m.status = http.StatusBadRequest
	for name, ask := range asks {
		check(name, ask)
	}
	m.status = 0
	for _, reply := range []string{"hidden", `{"points":"hidden","scores":"hidden"}`, `{"points":[{"id":"hidden"}],"scores":{"hidden":1}}`, `{hidden}`} {
		m.reply = func(string) string { return reply }
		check("briefing", asks["briefing"])
		check("ranking", asks["ranking"])
	}
	m.reply = func(string) string { return " " }
	check("summary", asks["summary"])
	if l.Count(`SELECT count(*) FROM settings WHERE name = 'briefing'`)+l.Count(`SELECT count(*) FROM summaries`) != 0 {
		t.Error("kept something from a failure")
	}
}

func TestScoresAreRefreshedWhenVotesChange(t *testing.T) {
	l, m := testModel(t)
	add(l, 30, "hn", "", "Liked", 72*time.Hour, "rating = 1")
	add(l, 120, "reddit", "lamps", "New", 0, "")
	add(l, 10, "reddit", "lamps", "Old", 50*time.Hour, "")
	l.Do(`INSERT INTO scores SELECT id, 10 FROM items WHERE title LIKE 'Old %'`)
	update := func(requests int) {
		t.Helper()
		m.asked = nil
		ai.Elapse(l.App.AI, time.Hour)
		if err := l.App.AI.UpdateScores(t.Context()); err != nil || len(m.asked) != requests {
			t.Fatalf("got %d requests, want %d, %v", len(m.asked), requests, err)
		}
	}
	update(3)
	update(0) // Nothing has changed.
	add(l, ai.MinVotes-1, "hn", "", "Few", 72*time.Hour, "rating = 1")
	update(0)

	add(l, 1, "hn", "", "Last", 72*time.Hour, "rating = -1")
	l.Do(`UPDATE scores SET score = 99 WHERE item_id IN (SELECT id FROM items WHERE title IN ('New 100', 'New 101'))`)
	l.Do(`UPDATE items SET read = 1 WHERE title = 'New 101'`)
	l.Do(`UPDATE items SET rating = 1 WHERE title = 'New 5'`)
	before := l.Count(`SELECT sum(id * (rating + 2 * read + 5)) FROM items`)

	// Without new stories it is one request an hour, the best first, and never for what the reader touched.
	update(1)
	if got := fmt.Sprint(m.asked[0].New); !strings.Contains(got, "New 100") || strings.Contains(got, "New 101") || strings.Contains(got, "New 5]") || strings.Contains(got, "Old") {
		t.Errorf("asked again about %s", got)
	}
	if err := l.App.AI.UpdateScores(t.Context()); err != nil || len(m.asked) != 1 {
		t.Errorf("asked again within the hour, %v", err)
	}
	// New stories come first, and the rest of their request goes to the others.
	add(l, 30, "hn", "", "Newer", 0, "")
	update(1)
	if len(m.asked[0].New["hn"]) != 30 || len(m.asked[0].New["reddit/lamps"]) != 20 {
		t.Errorf("asked about %v", m.asked[0].New)
	}
	// A failure keeps the scores there are.
	held := l.Count(`SELECT sum(item_id * score) FROM scores`)
	m.asked, m.status = nil, http.StatusBadGateway
	ai.Elapse(l.App.AI, time.Hour)
	if err := l.App.AI.UpdateScores(t.Context()); err == nil || l.Count(`SELECT sum(item_id * score) FROM scores`) != held {
		t.Errorf("a failure changed the scores, %v", err)
	}
	m.status = 0
	update(1)
	update(0)
	if after := l.Count(`SELECT sum(id * (rating + 2 * read + 5)) FROM items WHERE title NOT LIKE 'Newer %'`); after != before {
		t.Error("changed what the reader did")
	}
	if got := l.Count(`SELECT count(*) FROM scores JOIN items ON id = item_id WHERE title LIKE 'Old %' AND score = 10`); got != 10 {
		t.Errorf("only %d older scores are as they were", got)
	}
}

func TestPromptHasALimit(t *testing.T) {
	l, m := testModel(t)
	long := strings.Repeat("🐙", 400)
	var items []store.Item
	for n := range 3000 {
		items = append(items, store.Item{Source: "reddit", ExternalID: fmt.Sprint(n), Title: fmt.Sprint(n, " ", long), Section: fmt.Sprint(n%59, long), At: time.Now().Add(-time.Duration(n) * time.Second)})
	}
	if err := l.Store.Save(t.Context(), items...); err != nil {
		t.Fatal(err)
	}
	l.Do(`UPDATE items SET rating = id % 3 - 1, read = 1 WHERE id > 60`)
	check := func() {
		t.Helper()
		m.asked, m.sizes = nil, nil
		l.App.AI.SyncNow()
		if err := l.App.AI.UpdateScores(t.Context()); err != nil || len(m.asked) != 2 {
			t.Fatalf("got %d requests, %v", len(m.asked), err)
		}
		for n, size := range m.sizes {
			if input := m.asked[n]; size > ai.MaxPrompt || len(input.Examples) == 0 || len(input.Similar) == 0 {
				t.Errorf("sent %d bytes with %d and %d kinds", size, len(input.Examples), len(input.Similar))
			}
		}
	}
	check()

	// Titles of a usual length take far less, with every example.
	l.Do(`DELETE FROM scores`)
	l.Do(`UPDATE items SET title = 'A made-up title of about the usual length, for post ' || external_id, section = 'section' || (id % 59)`)
	check()
	similar := 0
	for _, places := range m.asked[0].Similar {
		similar += len(flat(places))
	}
	if m.sizes[0] > ai.MaxPrompt/2 || similar != ai.MaxSimilar {
		t.Errorf("sent %d bytes with %d like the new ones", m.sizes[0], similar)
	}
}

func TestSourcesShareTheBatches(t *testing.T) {
	l, m := testModel(t)
	for source, each := range map[string]struct {
		count int
		age   time.Duration
	}{"reddit": {1000, 0}, "hn": {90, 20 * time.Hour}, "youtube": {30, 30 * time.Hour}, "podcast": {20, 30 * time.Hour}, "feed": {10, 40 * time.Hour}} {
		add(l, each.count, source, "", source, each.age, `section = 'Section ' || (id % 7)`)
	}
	add(l, 1, "link", "", "Link", 0, "")
	add(l, 5, "hn", "", "Liked", 72*time.Hour, "rating = 1")
	if err := l.App.AI.UpdateScores(t.Context()); err != nil {
		t.Fatal(err)
	}
	got, places := map[string]int{}, 0
	for _, input := range m.asked {
		count := 0
		for from, rows := range input.New {
			source, _, _ := strings.Cut(from, "/")
			got[source] += len(rows)
			count += len(rows)
		}
		if places += len(input.New); count != ai.BatchSize {
			t.Errorf("sent %d stories", count)
		}
	}
	if want := map[string]int{"feed": 10, "hn": 70, "podcast": 20, "reddit": 70, "youtube": 30}; len(m.asked) != ai.MaxBatches || !maps.Equal(got, want) {
		t.Errorf("sent %v in %d requests", got, len(m.asked))
	}
	if places > 5*7+ai.MaxBatches {
		t.Errorf("sections were split between batches: %d", places)
	}
	newest, err := l.Items(t.Context(), "source = 'reddit' AND id IN (SELECT item_id FROM scores)")
	if err != nil || len(newest) != 70 || newest[69].ExternalID != "reddit69" {
		t.Errorf("scored %d posts, %v", len(newest), err)
	}
}

func TestAFewStoriesWaitForMore(t *testing.T) {
	l, m := testModel(t)
	add(l, 5, "hn", "", "Liked", 72*time.Hour, "rating = 1")
	for _, each := range []struct {
		name            string
		count, requests int
		elapsed         time.Duration
	}{{"First", 1, 1, 0}, {"Few", ai.BatchSize/2 - 1, 1, 15 * time.Minute}, {"Enough", 1, 2, 15 * time.Minute}, {"One", 1, 2, 15 * time.Minute}, {"Later", 0, 3, time.Hour}} {
		add(l, each.count, "hn", "", each.name, 0, "")
		ai.Elapse(l.App.AI, each.elapsed)
		if err := l.App.AI.UpdateScores(t.Context()); err != nil || len(m.asked) != each.requests {
			t.Errorf("%s: got %d requests, %v", each.name, len(m.asked), err)
		}
	}
}

func TestRankingStopsWhenItIsOff(t *testing.T) {
	l, m := testModel(t)
	add(l, 5, "hn", "", "Liked", 0, "rating = 1")
	add(l, 3, "hn", "", "New", 0, "")
	p, err := l.Store.Preferences(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, on := range []bool{false, true} {
		p.Ranking = on
		if err := l.Store.SavePreferences(t.Context(), p); err != nil {
			t.Fatal(err)
		}
		if err := l.App.AI.UpdateScores(t.Context()); err != nil || (len(m.asked) > 0) != on {
			t.Errorf("on %v: got %v after %d requests", on, err, len(m.asked))
		}
		if offered := strings.Contains(l.Page("/hn"), ">For You<"); offered != on {
			t.Errorf("on %v: For You is offered %v", on, offered)
		}
	}
}
