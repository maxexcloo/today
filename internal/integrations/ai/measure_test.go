package ai_test

import (
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/config"
	"github.com/maxexcloo/today/internal/integrations/ai"
	"github.com/maxexcloo/today/internal/store"
)

// testCopy is a copy of the database of a made-up reader, who likes two subjects, dislikes two and passes over most
// others, with 200 likes brought in from long before. A tenth of the choices are by chance.
func testCopy(t *testing.T) string {
	l, random := apptest.New(t), rand.New(rand.NewPCG(3, 4))
	for source, count := range map[string]int{"hn": 800, "reddit": 2200} {
		if err := l.Store.Save(t.Context(), made(rand.New(rand.NewPCG(5, uint64(count))), source, count, "story", func(int) time.Time {
			return time.Now().Add(-time.Duration(random.IntN(30*24*60)) * time.Minute)
		})...); err != nil {
			t.Fatal(err)
		}
	}
	const likes, dislikes = `(title LIKE '%lamp%' OR title LIKE '%orbit%')`, `(title LIKE '%kettle%' OR title LIKE '%bridge%')`
	l.Do(`UPDATE items SET read = 1, rating = CASE WHEN id % 10 = 0 THEN 1 - id / 10 % 3 WHEN ` + likes + ` THEN 1 WHEN ` + dislikes + ` THEN -1 ELSE 0 END`)
	l.Do(`INSERT INTO skipped SELECT id, 0 FROM items WHERE rating = 0`)
	l.Do(`INSERT INTO bookmarks (item_id, wanted, at) SELECT id, 1, 1 FROM items WHERE rating = 1 AND id % 3 = 0`)
	if err := l.Store.Save(t.Context(), made(random, "hn", 1500, "imported", func(int) time.Time {
		return time.Now().Add(-time.Duration(31+random.IntN(200)) * 24 * time.Hour)
	})...); err != nil {
		t.Fatal(err)
	}
	l.Do(`DELETE FROM items WHERE external_id LIKE 'imported%' AND NOT ` + likes)
	l.Do(`UPDATE items SET rating = 1 WHERE external_id LIKE 'imported%'`)
	path := filepath.Join(t.TempDir(), "copy.db")
	l.Do(`VACUUM INTO ?`, path)
	return path
}

func TestMeasuring(t *testing.T) {
	path := testCopy(t)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.OpenCopy(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SetSetting(t.Context(), "name", "value"); err == nil {
		t.Error("the copy can be changed")
	}
	var alone, asked strings.Builder
	if err := ai.Measure(t.Context(), config.OpenAI{}, st, &alone); err != nil {
		t.Fatal(err)
	}
	t.Log("\n" + alone.String())
	m := &model{}
	server := httptest.NewServer(m)
	defer server.Close()
	conf := config.OpenAI{Key: "key", Model: "model", URL: server.URL}
	if err := ai.Measure(t.Context(), conf, st, &asked); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(alone.String(), "Model") || !strings.Contains(asked.String(), "Model") || len(m.asked) == 0 {
		t.Errorf("got %s", asked.String())
	}
	for _, title := range []string{"number", "section", "lamp", "example"} {
		if strings.Contains(asked.String(), title) {
			t.Errorf("wrote %q", title)
		}
	}
	// No example is from after the line, nor any story judged.
	earlier := map[string]bool{}
	for _, input := range m.asked {
		for _, kinds := range []map[store.Signal]map[string][]string{input.Examples, input.Similar} {
			for _, places := range kinds {
				for _, title := range flat(places) {
					earlier[title] = true
				}
			}
		}
	}
	for _, input := range m.asked {
		for _, rows := range input.New {
			for _, row := range rows {
				if earlier[row[1].(string)] {
					t.Errorf("%q is judged and an example", row[1])
				}
			}
		}
	}
	m.status = http.StatusBadRequest
	if err := ai.Measure(t.Context(), conf, st, &asked); err == nil || strings.Contains(err.Error(), "number") {
		t.Errorf("got %v", err)
	}
	if after, err := os.ReadFile(path); err != nil || string(after) != string(before) {
		t.Errorf("measuring changed the copy, %v", err)
	}
	if beside, _ := os.ReadDir(filepath.Dir(path)); len(beside) != 1 {
		t.Errorf("left %v", beside)
	}
}

func TestMeasuringNeedsChoices(t *testing.T) {
	l := apptest.New(t)
	if err := ai.Measure(t.Context(), config.OpenAI{}, l.Store, os.Stderr); err == nil {
		t.Error("measured nothing")
	}
	if _, err := store.OpenCopy(filepath.Join(t.TempDir(), "missing.db")); err == nil {
		t.Error("opened a missing copy")
	}
}
