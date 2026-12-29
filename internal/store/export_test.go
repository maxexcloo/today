package store

import (
	"context"
	"strings"
	"time"
)

// These are the queries as they were first written, which the ones in use must give the same rows as, in the same order.
const (
	plainTallies = `SELECT source, ` + itsOrigin + ` AS origin, SUM(NOT ` + isSeen + `) FROM items
		WHERE CASE WHEN source = 'reddit' AND ?1 != '' THEN id IN (SELECT item_id FROM listed WHERE period = ?1)
			WHEN source = 'book' THEN TRUE ELSE at >= ?2 AND at < ?3 AND ` + isDated + ` END
		GROUP BY source, origin COLLATE NOCASE`
	plainStrays = `SELECT list_id, url, title, section, at, CASE service WHEN 'youtube' THEN IFNULL((SELECT length FROM video_lengths WHERE video_lengths.url = held.url), 0) ELSE 0 END
		FROM (SELECT list_id, url, entries.title, section, at, service FROM entries JOIN lists ON lists.id = list_id
		UNION ALL SELECT 0, url, title, section, at, 'karakeep' FROM ` + stillKept + `) held
		WHERE CASE WHEN service IN ('podcast', 'youtube') THEN (service, url) NOT IN (SELECT source, url FROM items) ELSE url NOT IN (SELECT url FROM items WHERE NOT ` + isMedia + `) END`
)

// PlainTallies are what Tallies gives.
func (s *Store) PlainTallies(ctx context.Context, from, to time.Time, period string) (tallies []Tally, err error) {
	rows, err := s.db.QueryContext(ctx, plainTallies, period, from.Unix(), to.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var t Tally
		if err := rows.Scan(&t.Source, &t.Origin, &t.Unread); err != nil {
			return nil, err
		}
		tallies = append(tallies, t)
	}
	return tallies, rows.Err()
}

// PlainStrays are what Strays gives.
func (s *Store) PlainStrays(ctx context.Context) (strays []Stray, err error) {
	rows, err := s.db.QueryContext(ctx, plainStrays)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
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

// PlainContaining are what Containing and then Whole give.
func (s *Store) PlainContaining(ctx context.Context, words []string) ([]Item, error) {
	var patterns []any
	for _, word := range words {
		patterns = append(patterns, pattern(word))
	}
	return s.items(ctx, `NOT (source = 'trakt' AND url IN (SELECT url FROM items WHERE source = 'stremio'))`+strings.Repeat(` AND title || ' r/' || section || ' ' || url LIKE ? ESCAPE '\'`, len(words)), patterns...)
}
