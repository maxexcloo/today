package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"time"

	_ "modernc.org/sqlite"
)

const schema = `
CREATE TABLE IF NOT EXISTS items (
  id INTEGER PRIMARY KEY,
  source TEXT NOT NULL,
  external_id TEXT NOT NULL,
  title TEXT NOT NULL,
  url TEXT NOT NULL,
  discussion_url TEXT NOT NULL,
  section TEXT NOT NULL,
  points INTEGER NOT NULL,
  comments INTEGER NOT NULL,
  picture TEXT NOT NULL,
  at INTEGER NOT NULL,
  rating INTEGER NOT NULL DEFAULT 0,
  read INTEGER NOT NULL DEFAULT 0,
  watch TEXT NOT NULL DEFAULT '',
  playlist_item_id TEXT NOT NULL DEFAULT '',
  UNIQUE (source, external_id)
) STRICT;
CREATE INDEX IF NOT EXISTS items_at ON items (at);
CREATE TABLE IF NOT EXISTS listed (period TEXT NOT NULL, item_id INTEGER NOT NULL, PRIMARY KEY (period, item_id)) STRICT, WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS scores (item_id INTEGER PRIMARY KEY, score INTEGER NOT NULL) STRICT;
CREATE TABLE IF NOT EXISTS settings (name TEXT PRIMARY KEY, value TEXT NOT NULL) STRICT;
CREATE TABLE IF NOT EXISTS summaries (item_id INTEGER PRIMARY KEY, comments INTEGER NOT NULL, text TEXT NOT NULL) STRICT;
`

const columns = `id, source, external_id, title, url, discussion_url, section, points, comments, picture, at, rating, read, watch, playlist_item_id,
  id IN (SELECT item_id FROM scores WHERE score < 30)`

type item struct {
	ID            int64
	Source        string // feed, hn, reddit or youtube
	ExternalID    string
	Title         string
	URL           string
	DiscussionURL string
	Section       string // The subreddit, channel or feed.
	Points        int
	Comments      int
	Picture       string    // A Reddit post's picture on Redlib.
	At            time.Time // When it reached the front page, or was published elsewhere.
	Rating        int       // -1, 0 or 1
	Read          bool
	Watch         string // "", later or watched
	PlaylistItem  string // Its entry in the YouTube playlist.
	Unlikely      bool   // Whether the reader probably won't like it.
}

type store struct{ db *sql.DB }

func openStore(path string) (*store, error) {
	query := url.Values{"_pragma": {"busy_timeout(5000)", "journal_mode(WAL)", "synchronous(NORMAL)"}}
	db, err := sql.Open("sqlite", "file:"+path+"?"+query.Encode())
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(schema); err != nil {
		return nil, err
	}
	return &store{db}, nil
}

// save adds items, or refreshes what changes on ones already held.
func (s *store) save(ctx context.Context, items ...item) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, i := range items {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO items (source, external_id, title, url, discussion_url, section, points, comments, picture, at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (source, external_id) DO UPDATE SET
			  title = excluded.title, url = excluded.url, points = excluded.points, comments = excluded.comments,
			  picture = excluded.picture`,
			i.Source, i.ExternalID, i.Title, i.URL, i.DiscussionURL, i.Section, i.Points, i.Comments, i.Picture, i.At.Unix()); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// list replaces a longer period's posts with ones already saved, keeping those of the subreddits
// that were missed.
func (s *store) list(ctx context.Context, period string, posts []item, missed []string) error {
	kept, err := json.Marshal(missed)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM listed WHERE period = ? AND item_id NOT IN
		(SELECT id FROM items WHERE source = 'reddit' AND section COLLATE NOCASE IN (SELECT value FROM json_each(?)))`, period, string(kept)); err != nil {
		return err
	}
	for _, p := range posts {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO listed SELECT ?, id FROM items WHERE source = 'reddit' AND external_id = ?`, period, p.ExternalID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *store) items(ctx context.Context, where string, args ...any) ([]item, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+columns+` FROM items WHERE `+where+` ORDER BY at DESC, id DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []item
	for rows.Next() {
		var i item
		var at int64
		if err := rows.Scan(&i.ID, &i.Source, &i.ExternalID, &i.Title, &i.URL, &i.DiscussionURL, &i.Section, &i.Points,
			&i.Comments, &i.Picture, &at, &i.Rating, &i.Read, &i.Watch, &i.PlaylistItem, &i.Unlikely); err != nil {
			return nil, err
		}
		i.At = time.Unix(at, 0)
		items = append(items, i)
	}
	return items, rows.Err()
}

type tally struct {
	Source, Section string
	Items, Unread   int
}

// tallies count the items of each source and section between two times, busiest section first.
// Reddit's are those of a longer period when there is one.
func (s *store) tallies(ctx context.Context, from, to time.Time, period string) ([]tally, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT source, section, COUNT(*) AS items, SUM(read = 0) FROM items
		WHERE CASE WHEN source = 'reddit' AND ?1 != '' THEN id IN (SELECT item_id FROM listed WHERE period = ?1) ELSE at >= ?2 AND at < ?3 END
		GROUP BY source, section ORDER BY items DESC, section COLLATE NOCASE`, period, from.Unix(), to.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tallies []tally
	for rows.Next() {
		var t tally
		if err := rows.Scan(&t.Source, &t.Section, &t.Items, &t.Unread); err != nil {
			return nil, err
		}
		tallies = append(tallies, t)
	}
	return tallies, rows.Err()
}

func (s *store) item(ctx context.Context, id int64) (item, error) {
	items, err := s.items(ctx, "id = ?", id)
	if err != nil {
		return item{}, err
	}
	if len(items) == 0 {
		return item{}, sql.ErrNoRows
	}
	return items[0], nil
}

func (s *store) exec(ctx context.Context, query string, args ...any) error {
	_, err := s.db.ExecContext(ctx, query, args...)
	return err
}

func (s *store) setting(ctx context.Context, name string) (string, error) {
	var value string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE name = ?`, name).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return value, err
}

func (s *store) setSetting(ctx context.Context, name, value string) error {
	return s.exec(ctx, `INSERT INTO settings VALUES (?, ?) ON CONFLICT (name) DO UPDATE SET value = excluded.value`, name, value)
}
