// Package store keeps everything in one SQLite database, and is the only place with SQL. Live databases
// are opened as they are, so a table here never changes and a stored value never gets another name.
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"strconv"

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
CREATE INDEX IF NOT EXISTS items_url ON items (url);
-- The IDs of the libraries in BookOrbit that books are in.
CREATE TABLE IF NOT EXISTS book_libraries (item_id INTEGER PRIMARY KEY, library_id TEXT NOT NULL) STRICT, WITHOUT ROWID;
-- What else is known of the books among the items: BookOrbit's name for their status and how far the reader is,
-- from 0 to 100.
CREATE TABLE IF NOT EXISTS books (item_id INTEGER PRIMARY KEY, status TEXT NOT NULL, progress INTEGER NOT NULL) STRICT;
-- Created is 1 for a bookmark added to Karakeep from here, and 2 for another that the reader pressed
-- off here, until it is deleted there. Wanting one again must end a 2, so that only a press deletes it.
CREATE TABLE IF NOT EXISTS bookmarks (
  item_id INTEGER PRIMARY KEY,
  wanted INTEGER NOT NULL,
  at INTEGER NOT NULL,
  bookmark_id TEXT NOT NULL DEFAULT '',
  created INTEGER NOT NULL DEFAULT 0
) STRICT;
CREATE INDEX IF NOT EXISTS bookmarks_remote ON bookmarks (bookmark_id);
CREATE TABLE IF NOT EXISTS changes (
  list_id INTEGER NOT NULL,
  url TEXT NOT NULL,
  item_id INTEGER NOT NULL,
  wanted INTEGER NOT NULL,
  sent INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (list_id, url)
) STRICT;
-- Lists deleted from here, so that nothing brings one back or gives its ID to another.
CREATE TABLE IF NOT EXISTS deleted (list_id INTEGER PRIMARY KEY, service TEXT NOT NULL, remote_id TEXT NOT NULL) STRICT;
CREATE TABLE IF NOT EXISTS entries (
  list_id INTEGER NOT NULL,
  key TEXT NOT NULL,
  url TEXT NOT NULL,
  title TEXT NOT NULL,
  section TEXT NOT NULL,
  at INTEGER NOT NULL,
  position INTEGER NOT NULL,
  PRIMARY KEY (list_id, key)
) STRICT;
-- What else is known of the episodes among the items: their show's ID and their length and the reader's
-- position in seconds, where their audio is, whether they were among the last new ones read, and when
-- their own state was last asked for.
CREATE TABLE IF NOT EXISTS episodes (
  item_id INTEGER PRIMARY KEY,
  show TEXT NOT NULL,
  length INTEGER NOT NULL,
  position INTEGER NOT NULL,
  audio TEXT NOT NULL,
  fresh INTEGER NOT NULL DEFAULT 0,
  asked INTEGER NOT NULL
) STRICT;
-- Every link in Karakeep, in a list or not.
CREATE TABLE IF NOT EXISTS kept (
  key TEXT PRIMARY KEY,
  url TEXT NOT NULL,
  title TEXT NOT NULL,
  section TEXT NOT NULL,
  at INTEGER NOT NULL
) STRICT;
-- What each service last said the reader follows: YouTube's channels, by their IDs, as youtube and by
-- their feeds in Miniflux as miniflux, Pocket Casts' shows as podcast, and BookOrbit's libraries as book.
CREATE TABLE IF NOT EXISTS follows (service TEXT NOT NULL, id TEXT NOT NULL, title TEXT NOT NULL, PRIMARY KEY (service, id)) STRICT, WITHOUT ROWID;
-- What Karakeep's lists held when a reading of them began, until one gets through every list.
CREATE TABLE IF NOT EXISTS filed (list_id INTEGER NOT NULL, url TEXT NOT NULL, PRIMARY KEY (list_id, url)) STRICT, WITHOUT ROWID;
-- A Reddit post's flair, and whether it is marked NSFW or a spoiler, in words.
CREATE TABLE IF NOT EXISTS flairs (item_id INTEGER PRIMARY KEY, text TEXT NOT NULL) STRICT;
-- The IDs there of the stories on Hacker News's front page when it was last read.
CREATE TABLE IF NOT EXISTS hn_homepage (external_id TEXT PRIMARY KEY) STRICT, WITHOUT ROWID;
-- The numbers of saved Hacker News threads that aren't stories here, by their IDs there, with 0 for both until they are
-- known, and when to ask for them next.
CREATE TABLE IF NOT EXISTS hn_threads (
  external_id TEXT PRIMARY KEY,
  points INTEGER NOT NULL,
  comments INTEGER NOT NULL,
  due INTEGER NOT NULL
) STRICT, WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS listed (period TEXT NOT NULL, item_id INTEGER NOT NULL, PRIMARY KEY (period, item_id)) STRICT, WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS lists (
  id INTEGER PRIMARY KEY,
  service TEXT NOT NULL,
  remote_id TEXT NOT NULL DEFAULT '',
  parents TEXT NOT NULL DEFAULT '',
  title TEXT NOT NULL,
  renamed INTEGER NOT NULL DEFAULT 0,
  editable INTEGER NOT NULL DEFAULT 1,
  owned INTEGER NOT NULL DEFAULT 1,
  size INTEGER NOT NULL DEFAULT 0,
  read_at INTEGER NOT NULL DEFAULT 0
) STRICT;
CREATE UNIQUE INDEX IF NOT EXISTS lists_new ON lists (service, title) WHERE remote_id = '';
CREATE TABLE IF NOT EXISTS media (
  item_id INTEGER PRIMARY KEY,
  kind TEXT NOT NULL,
  width INTEGER NOT NULL,
  height INTEGER NOT NULL,
  hls TEXT NOT NULL,
  mp4 TEXT NOT NULL
) STRICT;
-- Entries on their way to another list, where list 0 is the Today playlist behind Queue.
CREATE TABLE IF NOT EXISTS moves (list_id INTEGER NOT NULL, url TEXT NOT NULL, to_id INTEGER NOT NULL, PRIMARY KEY (list_id, url)) STRICT;
CREATE TABLE IF NOT EXISTS nested (list_id INTEGER PRIMARY KEY, parent TEXT NOT NULL) STRICT;
-- Videos YouTube wouldn't add to a playlist, where list 0 is the one behind Queue, or for an episode Up Next.
CREATE TABLE IF NOT EXISTS refusals (
  list_id INTEGER NOT NULL,
  url TEXT NOT NULL,
  is_full INTEGER NOT NULL,
  at INTEGER NOT NULL,
  PRIMARY KEY (list_id, url)
) STRICT;
-- How many items the reader had said yes and no to when each score was made.
CREATE TABLE IF NOT EXISTS scored (item_id INTEGER PRIMARY KEY, yes INTEGER NOT NULL, no INTEGER NOT NULL) STRICT;
CREATE TABLE IF NOT EXISTS scores (item_id INTEGER PRIMARY KEY, score INTEGER NOT NULL) STRICT;
CREATE TABLE IF NOT EXISTS settings (name TEXT PRIMARY KEY, value TEXT NOT NULL) STRICT;
CREATE TABLE IF NOT EXISTS skipped (item_id INTEGER PRIMARY KEY, batch INTEGER NOT NULL) STRICT;
-- What Stremio's items are, episode, movie or series, whether a show or film is in Queue, and the address of the
-- episode a show goes on from, or "".
CREATE TABLE IF NOT EXISTS stremio (
  item_id INTEGER PRIMARY KEY,
  kind TEXT NOT NULL,
  queued INTEGER NOT NULL DEFAULT 0,
  resume TEXT NOT NULL DEFAULT ''
) STRICT;
-- What else Stremio last said of them: whether a show or film is in the library, and whether it or an episode was
-- watched there.
CREATE TABLE IF NOT EXISTS stremio_library (item_id INTEGER PRIMARY KEY, kept INTEGER NOT NULL, watched INTEGER NOT NULL) STRICT;
-- How far the reader is in a film, or in the episode a show goes on from, and how long that is, in seconds.
CREATE TABLE IF NOT EXISTS stremio_progress (item_id INTEGER PRIMARY KEY, position INTEGER NOT NULL, length INTEGER NOT NULL) STRICT;
-- Episodes and films of its library that aren't out yet, by the ID each is stored under once it is an item, with that
-- of its show, or the film's own. They are apart so that nothing counts, ranks or queues one before then.
CREATE TABLE IF NOT EXISTS stremio_upcoming (
  id TEXT PRIMARY KEY,
  kept_id TEXT NOT NULL,
  title TEXT NOT NULL,
  url TEXT NOT NULL,
  section TEXT NOT NULL,
  picture TEXT NOT NULL,
  at INTEGER NOT NULL
) STRICT, WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS summaries (item_id INTEGER PRIMARY KEY, comments INTEGER NOT NULL, text TEXT NOT NULL) STRICT;
-- What a service last said of an item, or was last sent and when. The kind is later, like, read or star,
-- or for an episode archived, played, position, progress, starred or upnext. Progress is whether it is among those
-- Pocket Casts has as in progress. A like of 0 is that the reader took it back, for a video on YouTube. One taken
-- back here, where a video's likes stay, is unliked.
CREATE TABLE IF NOT EXISTS synced (
  item_id INTEGER NOT NULL,
  kind TEXT NOT NULL,
  value INTEGER NOT NULL,
  sent INTEGER NOT NULL,
  PRIMARY KEY (item_id, kind)
) STRICT, WITHOUT ROWID;
-- Presses a service is still to be sent, of the same kinds or bookmark.
CREATE TABLE IF NOT EXISTS unsent (
  number INTEGER PRIMARY KEY AUTOINCREMENT,
  item_id INTEGER NOT NULL,
  kind TEXT NOT NULL,
  UNIQUE (item_id, kind)
) STRICT;
-- Every link ever seen in the Karakeep account that browser tabs are synced to, by its bookmark's ID there. Each
-- counts once, so they stay when their tabs are closed.
CREATE TABLE IF NOT EXISTS tabs (key TEXT PRIMARY KEY, url TEXT NOT NULL) STRICT, WITHOUT ROWID;
-- What Trakt's items were, from before Stremio took its place. Nothing reads or changes these now.
CREATE TABLE IF NOT EXISTS trakt (item_id INTEGER PRIMARY KEY, kind TEXT NOT NULL, watchlist INTEGER NOT NULL DEFAULT 0) STRICT;
-- How long videos are, in seconds, or 0 for those YouTube gave no length of, such as live or deleted ones.
CREATE TABLE IF NOT EXISTS video_lengths (url TEXT PRIMARY KEY, length INTEGER NOT NULL) STRICT, WITHOUT ROWID;
-- The IDs of the channels that videos are from.
CREATE TABLE IF NOT EXISTS videos (url TEXT PRIMARY KEY, channel TEXT NOT NULL) STRICT, WITHOUT ROWID;
-- How often each subreddit's page was opened on a day, such as 2026-01-31, or a channel's, show's or library's,
-- whose ID follows youtube:, podcast: or book: there.
CREATE TABLE IF NOT EXISTS visits (
  sub TEXT NOT NULL COLLATE NOCASE,
  day TEXT NOT NULL,
  count INTEGER NOT NULL,
  PRIMARY KEY (sub, day)
) STRICT, WITHOUT ROWID;
`

// Store is the open database.
type Store struct{ db *sql.DB }

// Open opens the database at a path, making what it lacks.
func Open(path string) (*Store, error) {
	query := url.Values{"_pragma": {"busy_timeout(5000)", "journal_mode(WAL)", "synchronous(NORMAL)"}}
	db, err := sql.Open("sqlite", "file:"+path+"?"+query.Encode())
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

// OpenCopy opens a copy of a database without ever changing it, not even to add what it lacks.
func OpenCopy(path string) (*Store, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	query := url.Values{"_pragma": {"query_only(1)"}, "mode": {"ro"}}
	// One with no log beside it can be read without making any file there.
	if log, err := os.Stat(path + "-wal"); err != nil || log.Size() == 0 {
		query.Set("immutable", "1")
	}
	db, err := sql.Open("sqlite", "file:"+path+"?"+query.Encode())
	if err != nil {
		return nil, err
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

// execute runs a statement in a transaction and gives how many rows it changed.
type execute = func(query string, args ...any) (int64, error)

// together runs statements in one transaction. The first must write, so that it waits for others'.
func (s *Store) together(ctx context.Context, run func(exec execute) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := run(executes(ctx, tx)); err != nil {
		return err
	}
	return tx.Commit()
}

func executes(ctx context.Context, tx *sql.Tx) execute {
	return func(query string, args ...any) (int64, error) {
		result, err := tx.ExecContext(ctx, query, args...)
		if err != nil {
			return 0, err
		}
		return result.RowsAffected()
	}
}

// each runs statements that take the same values in one transaction.
func (s *Store) each(ctx context.Context, values []any, statements ...string) error {
	return s.together(ctx, func(exec execute) error {
		for _, statement := range statements {
			if _, err := exec(statement, values...); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) exec(ctx context.Context, query string, args ...any) error {
	_, err := s.db.ExecContext(ctx, query, args...)
	return err
}

// affects is how many rows a statement changed.
func (s *Store) affects(ctx context.Context, query string, args ...any) (int64, error) {
	result, err := s.db.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// is asks a question whose answer is yes or no.
func (s *Store) is(ctx context.Context, query string, args ...any) (answer bool, err error) {
	err = s.db.QueryRowContext(ctx, query, args...).Scan(&answer)
	return answer, err
}

// array is values as JSON, for json_each in a statement.
func array[T any](values []T) (string, error) {
	encoded, err := json.Marshal(append([]T{}, values...))
	return string(encoded), err
}

// Setting is a named value, or "" when there is none.
func (s *Store) Setting(ctx context.Context, name string) (string, error) {
	var value string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE name = ?`, name).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return value, err
}

func (s *Store) SetSetting(ctx context.Context, name, value string) error {
	return s.exec(ctx, `INSERT INTO settings VALUES (?, ?) ON CONFLICT (name) DO UPDATE SET value = excluded.value`, name, value)
}

// SwapSetting changes a setting if it is still the old value, and gives whether it was.
func (s *Store) SwapSetting(ctx context.Context, name, old, value string) (bool, error) {
	n, err := s.affects(ctx, `UPDATE settings SET value = ? WHERE name = ? AND value = ?`, value, name, old)
	return n > 0, err
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
