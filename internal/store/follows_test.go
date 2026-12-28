package store_test

import (
	"fmt"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/store"
)

func TestAffinityWeighsWhatTheReaderDid(t *testing.T) {
	l := apptest.WithLists(t)
	l.Sync(false)
	list := l.ListOf("karakeep", "mine").ID
	// Each is done to item ?1, in a subreddit of the same name.
	for name, test := range map[string]struct {
		do   []string
		ago  int
		want int
	}{
		"untouched": {},
		"liked":     {do: []string{`UPDATE items SET rating = 1 WHERE id = ?1`}, want: 5},
		"disliked":  {do: []string{`UPDATE items SET rating = -1 WHERE id = ?1`}, want: -5},
		"saved":     {do: []string{`INSERT INTO bookmarks (item_id, wanted, at) VALUES (?1, 1, 0)`}, want: 3},
		"unsaved":   {do: []string{`INSERT INTO bookmarks (item_id, wanted, at) VALUES (?1, 0, 0)`}},
		"listed":    {do: []string{`INSERT INTO changes SELECT LIST, url, id, 1, 0 FROM items WHERE id = ?1`}, want: 3},
		"both": {do: []string{`INSERT INTO bookmarks (item_id, wanted, at) VALUES (?1, 1, 0)`,
			`INSERT INTO changes SELECT LIST, url, id, 1, 0 FROM items WHERE id = ?1`}, want: 3},
		"queued":  {do: []string{`UPDATE items SET watch = 'later' WHERE id = ?1`}, want: 3},
		"watched": {do: []string{`UPDATE items SET watch = 'watched' WHERE id = ?1`}, want: 3},
		"opened":  {do: []string{`UPDATE items SET read = 1 WHERE id = ?1`}, want: 1},
		"skipped": {do: []string{`UPDATE items SET read = 1 WHERE id = ?1`, `INSERT INTO skipped VALUES (?1, 0)`}},
		"all":     {do: []string{`UPDATE items SET rating = 1, read = 1, watch = 'later' WHERE id = ?1`, `INSERT INTO bookmarks (item_id, wanted, at) VALUES (?1, 1, 0)`}, want: 12},
		"old":     {do: []string{`UPDATE items SET rating = 1, read = 1 WHERE id = ?1`}, ago: 91},
	} {
		t.Run(name, func(t *testing.T) {
			at := time.Now().AddDate(0, 0, -test.ago)
			if err := l.Store.Save(t.Context(), store.Item{Source: "reddit", ExternalID: name, Title: name, URL: "https://example.com/" + name, Section: name, At: at}); err != nil {
				t.Fatal(err)
			}
			items, err := l.Items(t.Context(), `external_id = ?`, name)
			if err != nil || len(items) != 1 {
				t.Fatalf("got %v, %v", items, err)
			}
			for _, statement := range test.do {
				if err := l.Exec(t.Context(), strings.ReplaceAll(statement, "LIST", fmt.Sprint(list)), items[0].ID); err != nil {
					t.Fatal(err)
				}
			}
			affinity, err := l.Store.Affinity(t.Context())
			if err != nil || affinity[name] != test.want {
				t.Errorf("got %d, %v, want %d", affinity[name], err, test.want)
			}
		})
	}
}

func TestAffinityAddsUpForEachPlace(t *testing.T) {
	l := apptest.New(t)
	today := time.Now().Format(time.DateOnly)
	for n, i := range []store.Item{{Source: "reddit", Section: "Beta"}, {Source: "reddit", Section: "beta"}, {Source: "youtube", Section: "A channel"}, {Source: "podcast", Section: "A show", Show: "show"}, {Source: "hn"}} {
		i.ExternalID, i.Title, i.URL, i.At = fmt.Sprint(n), "An item", store.VideoURL(fmt.Sprint(n)), time.Now()
		if err := l.Store.Save(t.Context(), i); err != nil {
			t.Fatal(err)
		}
	}
	l.Do(`UPDATE items SET rating = 1`)
	l.Do(`INSERT INTO videos SELECT url, 'UCone' FROM items WHERE source = 'youtube'`)
	l.Do(`INSERT OR REPLACE INTO episodes SELECT id, 'show', 0, 0, '', 0, 0 FROM items WHERE source = 'podcast'`)
	l.Do(`INSERT INTO visits VALUES ('BETA', ?1, 2), ('youtube:UCone', ?1, 4)`, today)
	want := map[string]int{"beta": 12, "youtube:ucone": 9, "podcast:show": 5}
	if got, err := l.Store.Affinity(t.Context()); err != nil || !maps.Equal(got, want) {
		t.Errorf("got %v, %v, want %v", got, err, want)
	}
}
