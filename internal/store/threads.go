package store

import (
	"context"
	"time"
)

// ThreadsDue are the IDs of saved Hacker News threads that aren't stories here and whose numbers are to be asked for,
// the last saved first.
func (s *Store) ThreadsDue(ctx context.Context, limit int) ([]string, error) {
	saved, err := s.Saved(ctx)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, i := range saved {
		if id := i.Thread(); id != "" && i.Source != "hn" {
			ids = append(ids, id)
		}
	}
	encoded, err := array(ids)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT value FROM json_each(?) WHERE value NOT IN (SELECT external_id FROM items WHERE source = 'hn')
		AND value NOT IN (SELECT external_id FROM hn_threads WHERE due > ?) GROUP BY value ORDER BY MIN(key) LIMIT ?`, encoded, time.Now().Unix(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var due []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		due = append(due, id)
	}
	return due, rows.Err()
}

// ThreadAsked keeps when a saved thread is next to be asked for, and its numbers unless the story is empty.
func (s *Store) ThreadAsked(ctx context.Context, id string, story Item, due time.Time) error {
	numbers := ""
	if story.ExternalID != "" {
		numbers = ", points = excluded.points, comments = excluded.comments"
	}
	return s.exec(ctx, `INSERT INTO hn_threads (external_id, points, comments, due) VALUES (?, ?, ?, ?)
		ON CONFLICT (external_id) DO UPDATE SET due = excluded.due`+numbers, id, story.Points, story.Comments, due.Unix())
}

// ThreadNumbers are items with only the points and comments of Hacker News threads, by their IDs. A story here has
// its own.
func (s *Store) ThreadNumbers(ctx context.Context, ids []string) (map[string]Item, error) {
	encoded, err := array(ids)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `WITH asked AS (SELECT value FROM json_each(?)), stories AS
		(SELECT external_id, points, comments FROM items WHERE source = 'hn' AND external_id IN (SELECT value FROM asked))
		SELECT * FROM stories UNION ALL SELECT external_id, points, comments FROM hn_threads
		WHERE external_id IN (SELECT value FROM asked) AND external_id NOT IN (SELECT external_id FROM stories)`, encoded)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	numbers := map[string]Item{}
	for rows.Next() {
		var id string
		var i Item
		if err := rows.Scan(&id, &i.Points, &i.Comments); err != nil {
			return nil, err
		}
		numbers[id] = i
	}
	return numbers, rows.Err()
}
