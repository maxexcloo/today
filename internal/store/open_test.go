package store_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/maxexcloo/today/internal/store"
)

// contents are a database's tables and indexes as they were made, and every row.
func contents(t *testing.T, path string) (all []string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	read := func(query string) (rows [][]any) {
		found, err := db.Query(query)
		if err != nil {
			t.Fatal(err)
		}
		defer found.Close()
		columns, _ := found.Columns()
		for found.Next() {
			row, into := make([]any, len(columns)), make([]any, len(columns))
			for n := range row {
				into[n] = &row[n]
			}
			if err := found.Scan(into...); err != nil {
				t.Fatal(err)
			}
			rows = append(rows, row)
		}
		return rows
	}
	for _, made := range read(`SELECT type, name, IFNULL(sql, '') FROM sqlite_master ORDER BY name`) {
		all = append(all, fmt.Sprint(made...))
		if made[0] == "table" {
			for _, row := range read(fmt.Sprintf(`SELECT * FROM "%s"`, made[1])) {
				all = append(all, fmt.Sprint(made[1], row))
			}
		}
	}
	return all
}

func TestFlatDatabaseOpensAsItIs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "today.db")
	made, err := os.ReadFile("testdata/flat.sql")
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(string(made)); err != nil {
		t.Fatal(err)
	}
	db.Close()
	before := contents(t, path)

	s, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if i, err := s.Item(t.Context(), 1); err != nil || i.Title != "A story" || i.Rating != 1 || !i.Read || i.Bookmarked == 0 || !i.Listed {
		t.Errorf("got %+v, %v", i, err)
	}
	if i, err := s.Item(t.Context(), 2); err != nil || i.Watch != "later" || i.PlaylistItem != "entry" || i.Channel != "UCone" {
		t.Errorf("got %+v, %v", i, err)
	}
	if i, err := s.Item(t.Context(), 3); err != nil || i.Length != 3720 || i.Show == "" {
		t.Errorf("got %+v, %v", i, err)
	}
	// An episode kept before In Progress and Unplayed were there is in both.
	for name, read := range map[string]func(context.Context) ([]store.Item, error){"in progress": s.InProgress, "unplayed": s.Unplayed} {
		if items, err := read(t.Context()); err != nil || len(items) != 1 || items[0].ID != 3 {
			t.Errorf("%s: got %+v, %v", name, items, err)
		}
	}
	if follows, err := s.Follows(t.Context(), "youtube"); err != nil || len(follows) != 1 || follows[0].Title != "A Channel" {
		t.Errorf("got %+v, %v", follows, err)
	}
	if lists, err := s.Lists(t.Context(), "karakeep", "podcast", "youtube"); err != nil || len(lists) != 3 {
		t.Errorf("got %+v, %v", lists, err)
	}
	if value, err := s.Setting(t.Context(), "subreddits"); err != nil || value != "one two" {
		t.Errorf("got %q, %v", value, err)
	}
	if presses, err := s.Presses(t.Context(), "read"); err != nil || len(presses) != 1 {
		t.Errorf("got %+v, %v", presses, err)
	}
	s.Close()
	// Only the tables and indexes made since are added.
	added := func(line string) bool {
		return strings.HasPrefix(line, "indexitems_source_at") || strings.HasPrefix(line, "indexitems_url") || strings.HasPrefix(line, "tablebook_libraries") || strings.HasPrefix(line, "tablebooks") || strings.HasPrefix(line, "tablefiled") || strings.HasPrefix(line, "tableflairs") || strings.HasPrefix(line, "tablehn_") || strings.HasPrefix(line, "tablescored") || strings.HasPrefix(line, "tablestremio") || strings.HasPrefix(line, "tabletabs") || strings.HasPrefix(line, "tablevideo_lengths")
	}
	if after := slices.DeleteFunc(contents(t, path), added); !slices.Equal(after, before) {
		t.Errorf("opening it changed %q to %q", before, after)
	}

	// A new database is the same one.
	fresh := filepath.Join(t.TempDir(), "today.db")
	if s, err = store.Open(fresh); err != nil {
		t.Fatal(err)
	}
	s.Close()
	schema := func(path string) []string {
		return slices.DeleteFunc(contents(t, path), func(line string) bool { return len(line) < 6 || line[:5] != "table" && line[:5] != "index" })
	}
	if got, want := schema(fresh), schema(path); !slices.Equal(got, want) {
		t.Errorf("a new one has %q, not %q", got, want)
	}
}
