package ai_test

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/integrations/ai"
	"github.com/maxexcloo/today/internal/store"
)

// made is made-up stories of a usual size, from as many places as a reader may follow.
func made(random *rand.Rand, source string, count int, name string, at func(n int) time.Time) []store.Item {
	subjects := strings.Fields("lamp tide kettle garden bridge violin compiler orbit harbour battery lichen puzzle ferry printer meadow synth glacier router pottery telescope bakery tramway beetle archive saddle turbine quilt canal lantern sensor")
	verbs := strings.Fields("rebuilding measuring painting explaining selling restoring charting mapping testing borrowing")
	var items []store.Item
	for n := range count {
		pick := func(from []string) string { return from[random.IntN(len(from))] }
		i := store.Item{
			Source: source, ExternalID: fmt.Sprint(name, n), At: at(n), Points: random.IntN(900), Comments: random.IntN(300),
			Title: fmt.Sprintf("%s the old %s with a second %s for number %d", pick(verbs), pick(subjects), pick(subjects), random.IntN(5000)),
		}
		if source == "hn" {
			i.URL = fmt.Sprintf("https://site%d.example/%s%d", random.IntN(120), name, n)
		} else {
			i.Section = fmt.Sprint("section", random.IntN(40))
			i.URL = fmt.Sprintf("https://%s.example/%s%d", source, name, n)
		}
		items = append(items, i)
	}
	return items
}

// TestANormalDayCostsLess ranks two days of 1,500 posts and 200 Hacker News stories as they arrive, for a reader
// with months of likes, who goes on voting and passing stories over.
func TestANormalDayCostsLess(t *testing.T) {
	l := apptest.New(t)
	calls, sent, answered := 0, 0, 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Messages []struct{ Content string } }
		json.NewDecoder(r.Body).Decode(&body)
		reply := answer(body.Messages[1].Content)
		calls++
		sent += len(body.Messages[0].Content) + len(body.Messages[1].Content)
		answered += len(reply)
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": reply}}}})
	}))
	defer server.Close()
	l.SetModel(server.URL)
	random := rand.New(rand.NewPCG(1, 2))
	save := func(items []store.Item) {
		t.Helper()
		if err := l.Store.Save(t.Context(), items...); err != nil {
			t.Fatal(err)
		}
	}
	past := func(days int) func(int) time.Time {
		return func(int) time.Time {
			return time.Now().Add(-49*time.Hour - time.Duration(random.IntN(days*24))*time.Hour)
		}
	}
	save(made(random, "hn", 200, "imported", past(200)))
	l.Do(`UPDATE items SET rating = 1`)
	save(made(random, "reddit", 2500, "old", past(30)))
	save(made(random, "hn", 500, "older", past(30)))
	l.Do(`UPDATE items SET read = 1, rating = CASE WHEN id % 40 = 0 THEN 1 WHEN id % 60 = 1 THEN -1 ELSE 0 END WHERE id > 200`)
	l.Do(`INSERT INTO skipped SELECT id, 0 FROM items WHERE id > 200 AND id % 7 != 0`)

	posts, stories := made(random, "reddit", 1500, "new", func(int) time.Time { return time.Now() }), made(random, "hn", 200, "new", func(int) time.Time { return time.Now() })
	const updates = 2 * 24 * 4
	for n := range updates {
		save(posts[len(posts)*n/updates : len(posts)*(n+1)/updates])
		save(stories[len(stories)*n/updates : len(stories)*(n+1)/updates])
		if err := l.App.AI.UpdateScores(t.Context()); err != nil {
			t.Fatal(err)
		}
		ai.Elapse(l.App.AI, 15*time.Minute)
		// The reader looks four times a day, votes on a few and passes most others over.
		if n%24 == 23 {
			l.Do(`INSERT OR IGNORE INTO skipped SELECT id, 0 FROM items WHERE read = 0 AND id > 3200 AND id % 5 < 3`)
			l.Do(`UPDATE items SET rating = CASE WHEN id % 31 = 0 THEN 1 WHEN id % 47 = 0 THEN -1 ELSE rating END, read = id % 5 < 3 WHERE read = 0 AND id > 3200`)
		}
	}
	if left, err := l.Store.Unscored(t.Context(), time.Now().Add(-48*time.Hour)); err != nil || len(left) > ai.BatchSize {
		t.Errorf("%d are left, %v", len(left), err)
	}
	// Before examples were chosen for each batch, this took 192 calls and 970,000 tokens.
	if calls > 96 || sent/4 > 400_000 {
		t.Error("it costs too much")
	}
	t.Logf("%d calls, about %d tokens sent and %d answered", calls, sent/4, answered/4)
}

// answer scores every new story of a prompt from 40 to 89.
func answer(input string) string {
	var asked ai.Ranking
	json.Unmarshal([]byte(input), &asked)
	scores := map[string]int{}
	for _, rows := range asked.New {
		for _, row := range rows {
			n := int(row[0].(float64))
			scores[fmt.Sprint(n)] = 40 + n%50
		}
	}
	reply, _ := json.Marshal(map[string]any{"scores": scores})
	return string(reply)
}
