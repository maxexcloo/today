package main

import (
	"cmp"
	"context"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"
)

// visitsSince is the first day that counts towards the sidebar's order.
func visitsSince() time.Time { return midnight(time.Now()).AddDate(0, 0, -90) }

// visitName is what visits to a subreddit, channel or show are kept under. No subreddit has a colon.
func visitName(source, id string) string {
	if source == "reddit" {
		return id
	}
	return source + ":" + id
}

// visit counts opening a followed subreddit's, channel's or show's page, unless it was reached from that
// same page, as by changing one of its choices, or shows more of it. A failure only leaves the visit out.
func (a *app) visit(r *http.Request, v view) {
	from := strings.TrimSuffix(cameFrom(r).EscapedPath(), "/")
	page := view{Source: v.Source, Sub: v.Sub}.address()
	same := func(end string) bool { return strings.EqualFold(from, page+end) }
	if v.Sub == "" || r.URL.Query().Has("from") || slices.ContainsFunc([]string{"", "/new", "/top"}, same) {
		return
	}
	followed, err := a.store.follows(r.Context(), v.Source)
	if err == nil && slices.ContainsFunc(followed, func(f follow) bool { return strings.EqualFold(f.ID, v.Sub) }) {
		err = a.store.visit(r.Context(), visitName(v.Source, v.Sub))
	}
	if err != nil {
		log.Printf("Visit: %v", err)
	}
}

// visit adds one to today's visits to a name, and drops the days that no longer count.
func (s *store) visit(ctx context.Context, name string) error {
	return cmp.Or(
		s.exec(ctx, `INSERT INTO visits VALUES (?, ?, 1) ON CONFLICT (sub, day) DO UPDATE SET count = count + 1`, name, time.Now().Format(time.DateOnly)),
		s.exec(ctx, `DELETE FROM visits WHERE day < ?`, visitsSince().Format(time.DateOnly)),
	)
}

// visited is how often each name, in lower case, was visited or had an item opened. Nothing says when
// one was opened, so its own date decides whether it counts.
func (s *store) visited(ctx context.Context) (map[string]int, error) {
	since := visitsSince()
	rows, err := s.db.QueryContext(ctx, `SELECT LOWER(sub), SUM(count) FROM (
		SELECT sub, count FROM visits WHERE day >= ?
		UNION ALL SELECT CASE source WHEN 'reddit' THEN '' ELSE source || ':' END || `+itsOrigin+`, 1 FROM items WHERE source IN ('podcast', 'reddit', 'youtube') AND at >= ? AND `+isOpened+`
		) GROUP BY LOWER(sub)`, since.Format(time.DateOnly), since.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	visited := map[string]int{}
	for rows.Next() {
		var name string
		var count int
		if err := rows.Scan(&name, &count); err != nil {
			return nil, err
		}
		visited[name] = count
	}
	return visited, rows.Err()
}
