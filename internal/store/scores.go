package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Signal is something the reader can do with an item that says whether they like it.
type Signal string

const (
	Disliked   Signal = "disliked"
	Liked      Signal = "liked"
	Queued     Signal = "queued" // Kept to watch or hear, or watched or heard.
	Bookmarked Signal = "bookmarked"
	Listed     Signal = "listed"
	Opened     Signal = "opened"
)

var signals = map[Signal]string{
	Disliked:   "rating = -1",
	Liked:      "rating = 1",
	Queued:     "watch != ''",
	Bookmarked: isBookmarked,
	Listed:     isListed,
	Opened:     isOpened,
}

// isUntouched are the items the reader has done nothing with.
const isUntouched = `rating = 0 AND watch = '' AND read = 0 AND NOT ` + isBookmarked + ` AND NOT ` + isListed

// Signalled are the items the reader gave a signal, newest first. Books, episodes on TV and what is
// on Trakt's watchlist aren't ranked, so they are left out.
func (s *Store) Signalled(ctx context.Context, signal Signal) ([]Item, error) {
	where, ok := signals[signal]
	if !ok {
		return nil, fmt.Errorf("no signal called %s", signal)
	}
	return s.items(ctx, "source NOT IN ('book', 'trakt') AND ("+where+")")
}

// Unscored are the untouched items from after a time that have no score, newest first. Links the reader
// saved are no suggestions, and neither are their own books or what they follow on Trakt.
func (s *Store) Unscored(ctx context.Context, from time.Time) ([]Item, error) {
	return s.items(ctx, "at > ? AND source NOT IN ('book', 'link', 'trakt') AND "+isUntouched+" AND id NOT IN (SELECT item_id FROM scores)", from.Unix())
}

// SetScore keeps how much the reader will probably like an item, from 0 to 100.
func (s *Store) SetScore(ctx context.Context, id int64, score int) error {
	return s.exec(ctx, `INSERT OR REPLACE INTO scores VALUES (?, ?)`, id, score)
}

// Likely are the untouched items from after a time that the reader will probably like, best first and up to
// a limit from each source, so a busy one can't crowd out the rest.
func (s *Store) Likely(ctx context.Context, from time.Time, limit int) ([]Item, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, title, source, section, points, comments, score FROM (
			SELECT *, ROW_NUMBER() OVER (PARTITION BY source ORDER BY score DESC, points DESC, id DESC) AS place
			FROM items JOIN scores ON item_id = id WHERE at > ? AND score > 50 AND `+isUntouched+`)
		WHERE place <= ? ORDER BY score DESC, place, id DESC`, from.Unix(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []Item
	for rows.Next() {
		var i Item
		if err := rows.Scan(&i.ID, &i.Title, &i.Source, &i.Section, &i.Points, &i.Comments, &i.Score); err != nil {
			return nil, err
		}
		items = append(items, i)
	}
	return items, rows.Err()
}

// Summary is the summary held for an item's comments, or "" when there is none or there are now twice as
// many comments.
func (s *Store) Summary(ctx context.Context, id int64, comments int) (string, error) {
	var text string
	err := s.db.QueryRowContext(ctx, `SELECT text FROM summaries WHERE item_id = ? AND comments * 2 > ?`, id, comments).Scan(&text)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return text, err
}

// SetSummary keeps the summary of an item's comments, and how many there were.
func (s *Store) SetSummary(ctx context.Context, id int64, comments int, text string) error {
	return s.exec(ctx, `INSERT OR REPLACE INTO summaries VALUES (?, ?, ?)`, id, comments, text)
}
