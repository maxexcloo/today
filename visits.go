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

// visit counts opening a followed subreddit's page, unless it was reached from that same page, as by
// changing one of its choices, or shows more of it. A failure only leaves the visit out.
func (a *app) visit(r *http.Request, sub string) {
	from := strings.TrimSuffix(cameFrom(r).Path, "/")
	same := func(end string) bool { return strings.EqualFold(from, "/r/"+sub+end) }
	if sub == "" || r.URL.Query().Has("from") || slices.ContainsFunc([]string{"", "/new", "/top"}, same) {
		return
	}
	followed, err := a.store.setting(r.Context(), "subreddits")
	if err == nil && slices.ContainsFunc(strings.Fields(followed), func(name string) bool { return strings.EqualFold(name, sub) }) {
		err = a.store.visit(r.Context(), sub)
	}
	if err != nil {
		log.Printf("Visit: %v", err)
	}
}

// visit adds one to today's visits to a subreddit, and drops the days that no longer count.
func (s *store) visit(ctx context.Context, sub string) error {
	return cmp.Or(
		s.exec(ctx, `INSERT INTO visits VALUES (?, ?, 1) ON CONFLICT (sub, day) DO UPDATE SET count = count + 1`, sub, time.Now().Format(time.DateOnly)),
		s.exec(ctx, `DELETE FROM visits WHERE day < ?`, visitsSince().Format(time.DateOnly)),
	)
}

// visited is how often each subreddit, in lower case, was visited or had a post opened. Nothing says
// when a post was opened, so its own date decides whether it counts.
func (s *store) visited(ctx context.Context) (map[string]int, error) {
	since := visitsSince()
	rows, err := s.db.QueryContext(ctx, `SELECT LOWER(sub), SUM(count) FROM (
		SELECT sub, count FROM visits WHERE day >= ?
		UNION ALL SELECT section, 1 FROM items WHERE source = 'reddit' AND at >= ? AND `+isOpened+`
		) GROUP BY LOWER(sub)`, since.Format(time.DateOnly), since.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	visited := map[string]int{}
	for rows.Next() {
		var sub string
		var count int
		if err := rows.Scan(&sub, &count); err != nil {
			return nil, err
		}
		visited[sub] = count
	}
	return visited, rows.Err()
}
