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
-- their feeds in Miniflux as miniflux, and Pocket Casts' shows as podcast.
CREATE TABLE IF NOT EXISTS follows (service TEXT NOT NULL, id TEXT NOT NULL, title TEXT NOT NULL, PRIMARY KEY (service, id)) STRICT, WITHOUT ROWID;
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
CREATE TABLE IF NOT EXISTS scores (item_id INTEGER PRIMARY KEY, score INTEGER NOT NULL) STRICT;
CREATE TABLE IF NOT EXISTS settings (name TEXT PRIMARY KEY, value TEXT NOT NULL) STRICT;
CREATE TABLE IF NOT EXISTS skipped (item_id INTEGER PRIMARY KEY, batch INTEGER NOT NULL) STRICT;
CREATE TABLE IF NOT EXISTS summaries (item_id INTEGER PRIMARY KEY, comments INTEGER NOT NULL, text TEXT NOT NULL) STRICT;
-- What a service last said of an item, or was last sent and when. The kind is later, like, read or star,
-- or for an episode played, starred or upnext.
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
-- The IDs of the channels that videos are from.
CREATE TABLE IF NOT EXISTS videos (url TEXT PRIMARY KEY, channel TEXT NOT NULL) STRICT, WITHOUT ROWID;
-- How often each subreddit's page was opened on a day, such as 2026-01-31, or a channel's or show's, whose
-- ID follows youtube: or podcast: there.
CREATE TABLE IF NOT EXISTS visits (
  sub TEXT NOT NULL COLLATE NOCASE,
  day TEXT NOT NULL,
  count INTEGER NOT NULL,
  PRIMARY KEY (sub, day)
) STRICT, WITHOUT ROWID;
`

const columns = `id, source, external_id, title, url, discussion_url, section, points, comments, picture, at, rating, read, watch, playlist_item_id,
  IFNULL((SELECT score FROM scores WHERE item_id = items.id), 50),
  IFNULL(kind, ''), IFNULL(width, 0), IFNULL(height, 0), IFNULL(hls, ''), IFNULL(mp4, ''),
  COALESCE((SELECT bookmarks.at FROM bookmarks WHERE item_id = items.id AND wanted = 1), 0), ` + isListed + `,
  IFNULL((SELECT show FROM episodes WHERE episodes.item_id = items.id), ''), IFNULL((SELECT length FROM episodes WHERE episodes.item_id = items.id), 0),
  CASE source WHEN 'youtube' THEN IFNULL((SELECT channel FROM videos WHERE videos.url = items.url), '') ELSE '' END`

const isBookmarked = `id IN (SELECT item_id FROM bookmarks WHERE wanted = 1)`

type item struct {
	ID            int64
	Source        string // feed, hn, link, podcast, reddit or youtube
	ExternalID    string
	Title         string
	URL           string
	DiscussionURL string
	Section       string // The subreddit, channel, feed, show or a saved link's site.
	Points        int
	Comments      int
	Picture       string    // A Reddit post's picture on Redlib.
	At            time.Time // When it reached the front page, was published elsewhere or was saved.
	Rating        int       // -1, 0 or 1
	Read          bool
	Watch         string // "", later or watched
	PlaylistItem  string // Its entry in the YouTube playlist.
	Score         int    // How much the reader will probably like it, from 0 to 100, or 50 when it isn't scored.
	Bookmarked    int64  // When the reader bookmarked it, in milliseconds, or 0.
	Listed        bool   // Whether a list the reader fills holds it.
	Media         media
	Show          string // The ID of an episode's show.
	Length        int    // An episode's, in seconds, or 0 when it isn't known.
	Channel       string // The ID of a video's channel on YouTube, or "" when it isn't known.
}

// media is what a Reddit post shows large. Its picture, or its video's still, is the item's Picture.
type media struct {
	Kind          string // "", image or video
	Width, Height int    // 0 when Redlib doesn't say.
	HLS, MP4      string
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
		var id int64
		if err := tx.QueryRowContext(ctx, `
			INSERT INTO items (source, external_id, title, url, discussion_url, section, points, comments, picture, at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (source, external_id) DO UPDATE SET
			  title = excluded.title, url = excluded.url, points = excluded.points, comments = excluded.comments,
			  picture = excluded.picture
			RETURNING id`,
			i.Source, i.ExternalID, i.Title, i.URL, i.DiscussionURL, i.Section, i.Points, i.Comments, i.Picture, i.At.Unix()).Scan(&id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM media WHERE item_id = ?`, id); err != nil {
			return err
		}
		if m := i.Media; m.Kind != "" {
			if _, err := tx.ExecContext(ctx, `INSERT INTO media (item_id, kind, width, height, hls, mp4) VALUES (?, ?, ?, ?, ?, ?)`,
				id, m.Kind, m.Width, m.Height, m.HLS, m.MP4); err != nil {
				return err
			}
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
	rows, err := s.db.QueryContext(ctx, `SELECT `+columns+` FROM items LEFT JOIN media ON item_id = id WHERE `+where+` ORDER BY at DESC, id DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []item
	for rows.Next() {
		var i item
		var at int64
		if err := rows.Scan(&i.ID, &i.Source, &i.ExternalID, &i.Title, &i.URL, &i.DiscussionURL, &i.Section, &i.Points,
			&i.Comments, &i.Picture, &at, &i.Rating, &i.Read, &i.Watch, &i.PlaylistItem, &i.Score,
			&i.Media.Kind, &i.Media.Width, &i.Media.Height, &i.Media.HLS, &i.Media.MP4, &i.Bookmarked, &i.Listed, &i.Show, &i.Length, &i.Channel); err != nil {
			return nil, err
		}
		i.At = time.Unix(at, 0)
		items = append(items, i)
	}
	return items, rows.Err()
}

type tally struct {
	Source, Origin string
	Unread         int
}

// tallies count the items of each source and subreddit, ignoring its case, channel or show, between two times.
// Reddit's are those of a longer period when there is one.
func (s *store) tallies(ctx context.Context, from, to time.Time, period string) ([]tally, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT source, `+itsOrigin+` AS origin, SUM(read = 0) FROM items
		WHERE CASE WHEN source = 'reddit' AND ?1 != '' THEN id IN (SELECT item_id FROM listed WHERE period = ?1) ELSE at >= ?2 AND at < ?3 END
		GROUP BY source, origin COLLATE NOCASE`, period, from.Unix(), to.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tallies []tally
	for rows.Next() {
		var t tally
		if err := rows.Scan(&t.Source, &t.Origin, &t.Unread); err != nil {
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

// bookmark keeps the reader's choice to bookmark an item, for syncBookmarks to carry out.
func bookmark(exec execute, id int64) error {
	marked, err := exec(`INSERT INTO bookmarks (item_id, wanted, at) VALUES (?, 1, ?)
		ON CONFLICT (item_id) DO UPDATE SET wanted = 1, at = CASE WHEN created = 2 THEN at ELSE excluded.at END, created = created = 1 WHERE wanted = 0`, id, time.Now().UnixMilli())
	if err != nil || marked == 0 {
		return err
	}
	if _, err := exec(unsent("star", "source = 'feed'"), id); err != nil {
		return err
	}
	_, err = exec(unsent("bookmark", "TRUE"), id)
	return err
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

// refuse keeps that a service wouldn't add an item to a list, or to the Today playlist or Up Next for 0.
func (s *store) refuse(ctx context.Context, list int64, url string, err error) error {
	return s.exec(ctx, `INSERT OR REPLACE INTO refusals (list_id, url, is_full, at) VALUES (?, ?, ?, ?)`, list, url, errors.Is(err, errFull), time.Now().Unix())
}

// refused says which videos or episodes a service wouldn't add to a list: all those still in Queue, or
// a playlist's of the last week.
func (s *store) refused(ctx context.Context, source string, list int64) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT is_full, GROUP_CONCAT(title, ', ') FROM refusals JOIN items USING (url)
		WHERE list_id = ? AND source = ? AND CASE WHEN list_id = 0 THEN watch = 'later' ELSE refusals.at > ? END
		AND (list_id, url) NOT IN (SELECT list_id, url FROM entries) GROUP BY is_full`, list, source, time.Now().AddDate(0, 0, -7).Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var lines []string
	for rows.Next() {
		var full bool
		var titles string
		if err := rows.Scan(&full, &titles); err != nil {
			return nil, err
		}
		line := "YouTube refused to add to the playlist: "
		if source == "podcast" {
			line = "Pocket Casts refused to add to Up Next: "
		} else if full {
			line = "The YouTube playlist is full, so these were not added: "
		}
		lines = append(lines, line+titles)
	}
	return lines, rows.Err()
}
