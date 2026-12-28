package apptest

import (
	"github.com/maxexcloo/today/internal/store"
)

// Sync reads the lists of Karakeep and YouTube, then sends the changes and bookmarks.
func (t *Test) Sync(wantError bool) {
	t.Helper()
	k, y := t.SyncLists("karakeep"), t.SyncLists("youtube")
	if (k != nil) != wantError || (y != nil) != wantError {
		t.Fatalf("got %v and %v", k, y)
	}
	if err := t.App.Karakeep.SyncBookmarks(t.Context()); (err != nil) != wantError {
		t.Fatalf("got %v", err)
	}
}

// SyncAll does what the loop of Karakeep does when everything is due.
func (t *Test) SyncAll(wantError bool) {
	t.Helper()
	failed := t.SyncLists("karakeep")
	if err := t.App.Karakeep.ReadBookmarks(t.Context()); err != nil {
		failed = err
	}
	if err := t.App.Karakeep.SyncBookmarks(t.Context()); err != nil {
		failed = err
	}
	if (failed != nil) != wantError {
		t.Fatalf("got %v", failed)
	}
}

// Feeds reads Miniflux and sends what it lacks.
func (t *Test) Feeds(wantError bool) {
	t.Helper()
	if err := t.App.Miniflux.Update(t.Context()); (err != nil) != wantError {
		t.Fatalf("got %v", err)
	}
}

// SyncQueue syncs the Today playlist and checks how many changes were asked of YouTube in all.
func (t *Test) SyncQueue(wantError bool, changes int) {
	t.Helper()
	if err := t.App.YouTube.SyncQueue(t.Context()); (err != nil) != wantError {
		t.Fatalf("got %v", err)
	}
	if len(t.YouTube.Changes) != changes {
		t.Fatalf("asked YouTube for %v", t.YouTube.Changes)
	}
}

// Likes sends what is queued and checks how many ratings YouTube was sent in all.
func (t *Test) Likes(want int) {
	t.Helper()
	if err := t.App.YouTube.SendLikes(t.Context()); err != nil {
		t.Fatal(err)
	}
	sent := 0
	for _, change := range t.YouTube.Changes {
		if change == "POST /videos/rate" {
			sent++
		}
	}
	if sent != want {
		t.Errorf("asked YouTube for %v", t.YouTube.Changes)
	}
}

// List is the only list with a title.
func (t *Test) List(title string) store.List {
	t.Helper()
	lists, err := t.Lists(t.Context(), "title = ?", title)
	if err != nil || len(lists) != 1 {
		t.Fatalf("got %v, %v", lists, err)
	}
	return lists[0]
}

// ListOf is a service's list by its title.
func (t *Test) ListOf(service, title string) store.List {
	t.Helper()
	lists, err := t.Lists(t.Context(), "service = ? AND title = ?", service, title)
	if err != nil || len(lists) != 1 {
		t.Fatalf("got %v, %v", lists, err)
	}
	return lists[0]
}

// Expect checks how many entries each service holds, and that the pages agree.
func (t *Test) Expect(entries int) {
	t.Helper()
	if len(t.Karakeep.Lists["mine"]) != entries || len(t.YouTube.Entries) != entries {
		t.Errorf("got %v and %v", t.Karakeep.Lists, t.YouTube.Entries)
	}
	t.ExpectShown(entries)
}

// ExpectShown checks how many entries the lists have here.
func (t *Test) ExpectShown(entries int) {
	t.Helper()
	lists, err := t.Lists(t.Context(), "title = 'mine'")
	if err != nil || len(lists) != 2 || lists[0].Count != entries || lists[1].Count != entries {
		t.Errorf("got %+v, %v", lists, err)
	}
}

// Holds checks whether Karakeep has a bookmark.
func (t *Test) Holds(id string, want bool) {
	t.Helper()
	if _, held := t.Karakeep.Bookmarks[id]; held != want {
		t.Errorf("Karakeep has %v", t.Karakeep.Bookmarks)
	}
}

// Item is one that must be held.
func (t *Test) Item(id int64) store.Item {
	t.Helper()
	i, err := t.Store.Item(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return i
}

// Opened is whether an item was opened.
func (t *Test) Opened(id int64) bool {
	t.Helper()
	items, err := t.Items(t.Context(), Opened+` AND id = ?`, id)
	if err != nil {
		t.Fatal(err)
	}
	return len(items) == 1
}

// Rated checks an item's rating.
func (t *Test) Rated(id int64, want int) {
	t.Helper()
	if got := t.Item(id).Rating; got != want {
		t.Errorf("item %d is rated %d, want %d", id, got, want)
	}
}

// Count is a query's number.
func (t *Test) Count(query string) (n int) {
	t.Helper()
	if err := t.DB.QueryRow(query).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Do runs a statement that must work.
func (t *Test) Do(query string, args ...any) {
	t.Helper()
	if err := t.Exec(t.Context(), query, args...); err != nil {
		t.Fatal(err)
	}
}

// Stored is how many rows each table has, but for the settings.
func (t *Test) Stored() map[string]int {
	t.Helper()
	rows, err := t.DB.QueryContext(t.Context(), `SELECT name FROM sqlite_master WHERE type = 'table' AND name != 'settings'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	counts := map[string]int{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		counts[name] = 0
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for name := range counts {
		counts[name] = t.Count(`SELECT count(*) FROM ` + name)
	}
	return counts
}
