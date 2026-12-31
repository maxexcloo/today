package store_test

import (
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/apptest"
)

func TestFasterQueriesGiveTheSameRows(t *testing.T) {
	l := apptest.New(t)
	r := rand.New(rand.NewSource(1))
	pick := func(from ...string) string { return from[r.Intn(len(from))] }
	address := func() string { return fmt.Sprintf("https://site%d.example/%d", r.Intn(5), r.Intn(150)) }
	title := func() string {
		return pick("Rust", "Écoute", "İnk", "What’s", "100%") + " " + pick("story", "Trust", "is_odd()", "a") + fmt.Sprint(r.Intn(9))
	}
	today := time.Now()
	tx, err := l.DB.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	do := func(statement string, args ...any) {
		t.Helper()
		if _, err := tx.ExecContext(t.Context(), statement, args...); err != nil {
			t.Fatal(err)
		}
	}
	for id := range 1500 {
		source := pick("book", "feed", "hn", "link", "podcast", "reddit", "stremio", "youtube")
		link := address()
		do(`INSERT INTO items (id, source, external_id, title, url, discussion_url, section, points, comments, picture, at, read) VALUES (?, ?, ?, ?, ?, '', ?, 0, 0, '', ?, ?)`,
			id+1, source, fmt.Sprint(r.Intn(1<<40)), title(), link, pick("Rust", "rust", "RUST", "Other"), today.Add(-time.Duration(r.Intn(96))*time.Hour).Unix(), r.Intn(2))
		switch source {
		case "book":
			do(`INSERT INTO book_libraries VALUES (?, ?)`, id+1, pick("1", "2"))
		case "podcast":
			do(`INSERT INTO episodes VALUES (?, ?, 1, 0, '', 0, 0)`, id+1, pick("show", "other"))
			do(`UPDATE items SET watch = ? WHERE id = ?`, pick("", "watched"), id+1)
		case "stremio":
			do(`INSERT INTO stremio (item_id, kind) VALUES (?, ?)`, id+1, pick("episode", "movie", "series"))
		case "youtube":
			do(`INSERT OR IGNORE INTO videos VALUES (?, ?)`, link, pick("UCone", "UCtwo"))
			do(`INSERT OR IGNORE INTO video_lengths VALUES (?, 60)`, link)
		}
		if r.Intn(4) == 0 {
			do(`INSERT INTO listed VALUES (?, ?)`, pick("week", "month", ""), id+1)
		}
		if r.Intn(9) == 0 {
			do(`INSERT INTO bookmarks (item_id, wanted, at) VALUES (?, ?, 5)`, id+1, r.Intn(2))
		}
	}
	for n := range 400 {
		id := 9 - n%9 // Out of order, as lists are read when they change.
		do(`INSERT OR IGNORE INTO lists (id, service, remote_id, title) VALUES (?, ?, ?, 'A list')`, id, []string{"karakeep", "podcast", "youtube"}[id%3], id)
		do(`INSERT INTO entries VALUES (?, ?, ?, ?, 'Section', 1, 0)`, id, fmt.Sprint(r.Intn(1<<40)), address(), title())
		do(`INSERT INTO kept VALUES (?, ?, ?, 'Section', 1)`, fmt.Sprint(r.Intn(1<<40)), address(), title())
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	for _, period := range []string{"", "week", "none"} {
		for days := range 4 {
			from, to := today.AddDate(0, 0, -days-1), today.AddDate(0, 0, 1-days)
			got, err := l.Store.Tallies(t.Context(), from, to, period)
			want, failed := l.Store.PlainTallies(t.Context(), from, to, period)
			if err != nil || failed != nil || len(want) == 0 || !slices.Equal(got, want) {
				t.Errorf("%q, %d days ago: got %v, %v, want %v, %v", period, days, got, err, want, failed)
			}
		}
	}
	got, err := l.Store.Strays(t.Context())
	want, failed := l.Store.PlainStrays(t.Context())
	if err != nil || failed != nil || len(want) == 0 || !slices.Equal(got, want) {
		t.Errorf("got %d strays, %v, want %d, %v", len(got), err, len(want), failed)
	}
	for _, words := range [][]string{{"rust"}, {"écoute", "a"}, {"100%"}, {"is_odd()"}, {"what's"}, {"r/rust"}, {"site1"}, {"missing"}} {
		got, err := l.Store.Containing(t.Context(), words)
		whole, incomplete := l.Store.Whole(t.Context(), got)
		for n, i := range whole {
			if i.Bookmarked != got[n].Bookmarked {
				t.Errorf("got %+v, want %+v", got[n], i)
			}
		}
		want, failed := l.Store.PlainContaining(t.Context(), words)
		if err != nil || incomplete != nil || failed != nil || !slices.Equal(whole, want) || len(want) == 0 && words[0] != "missing" {
			t.Errorf("%q: got %d, %v, %v, want %d, %v", words, len(whole), err, incomplete, len(want), failed)
		}
	}
}

func TestADayIsFoundWithoutReadingItsSource(t *testing.T) {
	l := apptest.New(t)
	if plan, err := l.Store.DayPlan(t.Context()); err != nil || !strings.Contains(plan, "(source=? AND at>? AND at<?)") {
		t.Errorf("got %q, %v", plan, err)
	}
}
