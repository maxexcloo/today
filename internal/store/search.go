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

// Containing are the items that may hold every word, which is for the caller to decide. One kept from Trakt is left
// out once Stremio has it too.
func (s *Store) Containing(ctx context.Context, words []string) ([]Item, error) {
	var patterns []any
	for _, word := range words {
		patterns = append(patterns, pattern(word))
	}
	return s.items(ctx, `NOT (source = 'trakt' AND url IN (SELECT url FROM items WHERE source = 'stremio'))`+strings.Repeat(` AND title || ' r/' || section || ' ' || url LIKE ? ESCAPE '\'`, len(words)), patterns...)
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

// Strays are every list's. Joining these to the items found would take seconds, as entries have no index by
// address.
func (s *Store) Strays(ctx context.Context) ([]Stray, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT list_id, url, title, section, at, CASE service WHEN 'youtube' THEN IFNULL((SELECT length FROM video_lengths WHERE video_lengths.url = held.url), 0) ELSE 0 END
		FROM (SELECT list_id, url, entries.title, section, at, service FROM entries JOIN lists ON lists.id = list_id
		UNION ALL SELECT 0, url, title, section, at, 'karakeep' FROM `+stillKept+`) held
		WHERE CASE WHEN service IN ('podcast', 'youtube') THEN (service, url) NOT IN (SELECT source, url FROM items) ELSE url NOT IN (SELECT url FROM items WHERE NOT `+isMedia+`) END`)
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
