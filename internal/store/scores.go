package store

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"
)

// Signal is something the reader can do with an item that says whether they like it.
type Signal string

const (
	Disliked Signal = "disliked"
	Saved    Signal = "saved" // Bookmarked, in a list, kept to watch or hear, or watched or heard.
	Liked    Signal = "liked"
	Opened   Signal = "opened"
	Passed   Signal = "passed" // Read without being opened.
)

var signals = map[Signal]string{
	Disliked: "rating = -1",
	Saved:    "watch != '' OR " + isBookmarked + " OR " + isListed,
	Liked:    "rating = 1",
	Opened:   isOpened,
	Passed:   "read = 1 AND id IN (SELECT item_id FROM skipped)",
}

// isUntouched are the items the reader has done nothing with.
const isUntouched = `rating = 0 AND watch = '' AND read = 0 AND NOT ` + isBookmarked + ` AND NOT ` + isListed

// maxWeak is how many of the newest items only opened or passed over are read, as each says little and they are most
// of what is stored.
const maxWeak = 2000

// Signalled are the items the reader gave a signal, newest first, with only what ranking needs of each: every one they
// voted on or saved, and the newest of the rest. Books and what is in Stremio aren't ranked, so they are left out.
func (s *Store) Signalled(ctx context.Context, signal Signal) ([]Item, error) {
	where, ok := signals[signal]
	if !ok {
		return nil, fmt.Errorf("no signal called %s", signal)
	}
	limit := -1
	if signal == Opened || signal == Passed {
		limit = maxWeak
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, source, title, url, discussion_url, section, points, comments, at FROM items
		WHERE source NOT IN ('book', 'stremio', 'trakt') AND (`+where+`) ORDER BY at DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []Item
	for rows.Next() {
		var i Item
		var at int64
		if err := rows.Scan(&i.ID, &i.Source, &i.Title, &i.URL, &i.DiscussionURL, &i.Section, &i.Points, &i.Comments, &at); err != nil {
			return nil, err
		}
		i.At = time.Unix(at, 0)
		items = append(items, i)
	}
	return items, rows.Err()
}

// isRankable are the untouched items from after a time. Links the reader saved are no suggestions, and neither are
// their own books or what they follow in Stremio.
const isRankable = `at > ? AND source NOT IN ('book', 'link', 'stremio', 'trakt') AND ` + isUntouched

// Unscored are the untouched items from after a time that have no score, newest first.
func (s *Store) Unscored(ctx context.Context, from time.Time) ([]Item, error) {
	return s.items(ctx, isRankable+" AND id NOT IN (SELECT item_id FROM scores)", from.Unix())
}

// Votes are how many items the reader said yes to, by liking or saving them, and no.
type Votes struct{ Yes, No int }

// Outdated are the untouched items from after a time scored when the votes differed by at least a number, the best
// first. One scored before that was kept counts as scored without any.
func (s *Store) Outdated(ctx context.Context, from time.Time, now Votes, change int) ([]Item, error) {
	items, err := s.items(ctx, isRankable+` AND id IN (SELECT scores.item_id FROM scores LEFT JOIN scored USING (item_id)
		WHERE ABS(? - IFNULL(yes, 0)) + ABS(? - IFNULL(no, 0)) >= ?)`, from.Unix(), now.Yes, now.No, change)
	slices.SortStableFunc(items, func(x, y Item) int { return cmp.Compare(y.Score, x.Score) })
	return items, err
}

// SetScores keeps how much the reader will probably like items, from 0 to 100, and the votes that was judged by.
func (s *Store) SetScores(ctx context.Context, scores map[int64]int, by Votes) error {
	return s.together(ctx, func(exec execute) error {
		for id, score := range scores {
			if _, err := exec(`INSERT OR REPLACE INTO scores VALUES (?, ?)`, id, score); err != nil {
				return err
			}
			if _, err := exec(`INSERT OR REPLACE INTO scored VALUES (?, ?, ?)`, id, by.Yes, by.No); err != nil {
				return err
			}
		}
		return nil
	})
}

// Likely are the untouched items from after a time that the reader will probably like, best first and up to
// a limit from each source, so a busy one can't crowd out the rest.
func (s *Store) Likely(ctx context.Context, from time.Time, limit int) ([]Item, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, title, url, source, section, points, comments, score FROM (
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
		if err := rows.Scan(&i.ID, &i.Title, &i.URL, &i.Source, &i.Section, &i.Points, &i.Comments, &i.Score); err != nil {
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
