package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Follow is a subreddit, channel or show the reader follows, or a library of their books. A subreddit's ID is its name.
type Follow struct{ ID, Title string }

// Follows are those of a source, as last read.
func (s *Store) Follows(ctx context.Context, source string) ([]Follow, error) {
	var follows []Follow
	if source == "reddit" {
		names, err := s.Setting(ctx, "subreddits")
		for _, name := range strings.Fields(names) {
			follows = append(follows, Follow{name, "r/" + name})
		}
		return follows, err
	}
	// Taking the last service of each gives YouTube's own title for a channel rather than Miniflux's.
	rows, err := s.db.QueryContext(ctx, `SELECT id, title, MAX(service) FROM follows WHERE service = ?1 OR ?1 = 'youtube' AND service = 'miniflux' GROUP BY id`, source)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var f Follow
		var service string
		if err := rows.Scan(&f.ID, &f.Title, &service); err != nil {
			return nil, err
		}
		f.Title = cmp.Or(f.Title, "Untitled")
		follows = append(follows, f)
	}
	return follows, rows.Err()
}

// SetFollows replaces what a service said is followed. Those missing are kept when it gave none, or not
// the whole list, and so is a title.
func (s *Store) SetFollows(ctx context.Context, service string, follows []Follow, whole bool) error {
	if len(follows) == 0 {
		return nil
	}
	encoded, err := json.Marshal(follows)
	if err != nil {
		return err
	}
	return s.together(ctx, func(exec execute) error {
		if _, err := exec(`INSERT INTO follows SELECT ?, value ->> 'ID', value ->> 'Title' FROM json_each(?) WHERE TRUE
			ON CONFLICT (service, id) DO UPDATE SET title = excluded.title WHERE excluded.title != ''`, service, string(encoded)); err != nil || !whole {
			return err
		}
		_, err := exec(`DELETE FROM follows WHERE service = ? AND id NOT IN (SELECT value ->> 'ID' FROM json_each(?))`, service, string(encoded))
		return err
	})
}

// OriginName is the title of a channel, show or library: the followed one's, or else that on the newest item held
// from it, though a book doesn't have its library's. There is none when it is neither.
func (s *Store) OriginName(ctx context.Context, source, id string) (string, error) {
	follows, err := s.Follows(ctx, source)
	if err != nil {
		return "", err
	}
	for _, f := range follows {
		if f.ID == id {
			return f.Title, nil
		}
	}
	title := ""
	err = s.db.QueryRowContext(ctx, `SELECT IIF(source = 'book', '', section) FROM items WHERE source = ? AND `+itsOrigin+` = ? ORDER BY at DESC LIMIT 1`, source, id).Scan(&title)
	return cmp.Or(title, "Untitled"), err
}

// Before is the last day before a time with anything, or anything unread, from a source, or only from an origin or with a
// progress, or false when there is none.
func (s *Store) Before(ctx context.Context, source, origin, progress string, unread bool, end time.Time) (time.Time, bool, error) {
	var at int64
	err := s.db.QueryRowContext(ctx, `SELECT at FROM items WHERE `+from+` AND at < ?3 AND NOT (?4 AND `+isSeen+`) AND `+isDated+` AND `+progresses[progress]+` ORDER BY at DESC LIMIT 1`, source, origin, end.Unix(), unread).Scan(&at)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, false, nil
	}
	return time.Unix(at, 0), err == nil, err
}

// SetChannels keeps the IDs of the channels that videos, by their addresses, are from.
func (s *Store) SetChannels(ctx context.Context, channels map[string]string) error {
	if len(channels) == 0 {
		return nil
	}
	encoded, err := json.Marshal(channels)
	if err != nil {
		return err
	}
	return s.exec(ctx, `INSERT INTO videos SELECT key, value FROM json_each(?) WHERE TRUE
		ON CONFLICT (url) DO UPDATE SET channel = excluded.channel WHERE channel != excluded.channel`, string(encoded))
}

// visitsSince is the first day that counts towards the sidebar's order.
func visitsSince() time.Time { return Midnight(time.Now()).AddDate(0, 0, -90) }

// VisitName is what visits to a subreddit, channel, show or library are kept under. No subreddit has a colon.
func VisitName(source, id string) string {
	if source == "reddit" {
		return id
	}
	return source + ":" + id
}

// Visit adds one to today's visits to a name, and drops the days that no longer count.
func (s *Store) Visit(ctx context.Context, name string) error {
	return cmp.Or(
		s.exec(ctx, `INSERT INTO visits VALUES (?, ?, 1) ON CONFLICT (sub, day) DO UPDATE SET count = count + 1`, name, time.Now().Format(time.DateOnly)),
		s.exec(ctx, `DELETE FROM visits WHERE day < ?`, visitsSince().Format(time.DateOnly)),
	)
}

// Affinity is how much the reader likes each name, in lower case, going by its page's visits and what they did
// with its items. Nothing says when they did that, so an item's own date decides whether it counts.
func (s *Store) Affinity(ctx context.Context) (map[string]int, error) {
	since := visitsSince()
	rows, err := s.db.QueryContext(ctx, `SELECT LOWER(name), SUM(points) FROM (
		SELECT sub AS name, count AS points FROM visits WHERE day >= ?
		UNION ALL SELECT CASE source WHEN 'reddit' THEN '' ELSE source || ':' END || `+itsOrigin+`,
			5 * rating + 3 * (`+isBookmarked+` OR `+isListed+`) + 3 * (watch IN ('later', 'watched')) + (`+isOpened+`)
			FROM items WHERE source IN ('book', 'podcast', 'reddit', 'youtube') AND at >= ?
		) GROUP BY LOWER(name)`, since.Format(time.DateOnly), since.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	affinity := map[string]int{}
	for rows.Next() {
		var name string
		var points int
		if err := rows.Scan(&name, &points); err != nil {
			return nil, err
		}
		affinity[name] = points
	}
	return affinity, rows.Err()
}

// Midnight is when a time's day started here.
func Midnight(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.Local)
}

// Channels are the IDs of the followed channels that videos, by their addresses, are from.
func (s *Store) Channels(ctx context.Context, addresses []string) (map[string]string, error) {
	channels := map[string]string{}
	encoded, err := array(addresses)
	if err != nil || len(addresses) == 0 {
		return channels, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT url, channel FROM videos WHERE url IN (SELECT value FROM json_each(?)) AND channel IN (SELECT id FROM follows)`, encoded)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var address, channel string
		if err := rows.Scan(&address, &channel); err != nil {
			return nil, err
		}
		channels[address] = channel
	}
	return channels, rows.Err()
}

// MatchChannels gives videos without a known channel the one followed channel with the title they were
// stored with.
func (s *Store) MatchChannels(ctx context.Context) error {
	return s.exec(ctx, `INSERT OR IGNORE INTO videos SELECT url, channel FROM items
		JOIN (SELECT title AS name, MIN(id) AS channel FROM follows WHERE service IN ('miniflux', 'youtube') GROUP BY title HAVING COUNT(DISTINCT id) = 1) ON name = section
		WHERE source = 'youtube'`)
}
