package store

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"
)

// pattern is a LIKE pattern for anything that may hold the word, which match then decides. LIKE
// ignores case only in ASCII, so other letters, quotes and i, which İ folds to, stand for any
// character.
func pattern(word string) string {
	var b strings.Builder
	for _, r := range word {
		switch {
		case r >= utf8.RuneSelf || strings.ContainsRune(`'"i`, r):
			b.WriteByte('_')
		case strings.ContainsRune(`%_\`, r):
			b.WriteByte('\\')
			fallthrough
		default:
			b.WriteRune(r)
		}
	}
	return "%" + b.String() + "%"
}

// Filing is an address in a list, where list 0 is all of Karakeep's bookmarks.
type Filing struct {
	List int64
	URL  string
}

// Containing are the items that may hold every word, the newest first, which is for the caller to decide. They have
// only what that and choosing between them takes, and Whole gives the rest. One kept from Trakt is left out once
// Stremio has it too.
func (s *Store) Containing(ctx context.Context, words []string) ([]Item, error) {
	var patterns []any
	for _, word := range words {
		patterns = append(patterns, pattern(word))
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, source, title, url, discussion_url, section, at, read, watch, IFNULL((SELECT watched FROM stremio_library WHERE item_id = items.id), 0),
		IFNULL((SELECT bookmarks.at FROM bookmarks WHERE item_id = items.id AND wanted = 1), 0)
		FROM items WHERE NOT (source = 'trakt' AND url IN (SELECT url FROM items WHERE source = 'stremio'))`+strings.Repeat(` AND title || ' r/' || section || ' ' || url LIKE ? ESCAPE '\'`, len(words))+`
		ORDER BY at DESC, id DESC`, patterns...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []Item
	for rows.Next() {
		var i Item
		var at int64
		if err := rows.Scan(&i.ID, &i.Source, &i.Title, &i.URL, &i.DiscussionURL, &i.Section, &at, &i.Read, &i.Watch, &i.Watched, &i.Bookmarked); err != nil {
			return nil, err
		}
		i.At = time.Unix(at, 0)
		items = append(items, i)
	}
	return items, rows.Err()
}

// Whole are the same items in the same order with all that is known of them. Entries that aren't items stay as they are.
func (s *Store) Whole(ctx context.Context, items []Item) ([]Item, error) {
	var ids []int64
	for _, i := range items {
		ids = append(ids, i.ID)
	}
	encoded, err := array(ids)
	if err != nil {
		return nil, err
	}
	found, err := s.items(ctx, `id IN (SELECT value FROM json_each(?))`, encoded)
	if err != nil {
		return nil, err
	}
	known := map[int64]Item{}
	for _, i := range found {
		known[i.ID] = i
	}
	var whole []Item
	for _, i := range items {
		if found, ok := known[i.ID]; ok {
			i = found
		}
		whole = append(whole, i)
	}
	return whole, nil
}

// Filings are what every list holds, without those nested in it.
func (s *Store) Filings(ctx context.Context) ([]Filing, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT list_id, url FROM `+held+` UNION ALL SELECT 0, url FROM `+stillKept)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var filings []Filing
	for rows.Next() {
		var f Filing
		if err := rows.Scan(&f.List, &f.URL); err != nil {
			return nil, err
		}
		filings = append(filings, f)
	}
	return filings, rows.Err()
}

// Stray is an entry of a list that isn't an item here.
type Stray struct {
	Filing
	Title, Section string
	At             time.Time
	Length         int // A video's, in seconds, or 0 when it isn't known.
}

// Strays are every list's, in the order they were read, and then those of all Karakeep's bookmarks. Search keeps the
// first of several for an address, so the order is fixed by the join.
func (s *Store) Strays(ctx context.Context) ([]Stray, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT list_id, url, title, section, at, CASE service WHEN 'youtube' THEN IFNULL((SELECT length FROM video_lengths WHERE video_lengths.url = held.url), 0) ELSE 0 END
		FROM (SELECT list_id, url, entries.title, section, at, service FROM entries CROSS JOIN lists ON lists.id = list_id
		UNION ALL SELECT 0, url, title, section, at, 'karakeep' FROM `+stillKept+`) held
		WHERE NOT EXISTS (SELECT 1 FROM items WHERE items.url = held.url AND CASE WHEN service IN ('podcast', 'youtube') THEN source = service ELSE NOT `+isMedia+` END)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var strays []Stray
	for rows.Next() {
		var e Stray
		var at int64
		if err := rows.Scan(&e.List, &e.URL, &e.Title, &e.Section, &at, &e.Length); err != nil {
			return nil, err
		}
		e.At = time.Unix(at, 0)
		strays = append(strays, e)
	}
	return strays, rows.Err()
}
