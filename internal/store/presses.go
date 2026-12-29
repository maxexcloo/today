package store

import (
	"context"
	"strconv"
	"time"
)

// isUnliked are the items, other than episodes, whose like or dislike the reader took back, here or on YouTube.
const isUnliked = `id IN (SELECT item_id FROM synced WHERE kind IN ('like', 'unliked') AND value = 0)`

// likePlaylisted likes the videos in YouTube playlists, unless the reader rated them or took their like back. An
// earlier version may have left a rating that was still to be sent.
const likePlaylisted = `UPDATE items SET rating = 1 WHERE rating = 0 AND source = 'youtube' AND NOT ` + isUnliked + `
	AND id NOT IN (SELECT item_id FROM unsent WHERE kind = 'like') AND url IN (SELECT url FROM ` + held + ` JOIN lists ON lists.id = list_id WHERE service = 'youtube')`

const isBookmarked = `id IN (SELECT item_id FROM bookmarks WHERE wanted = 1)`

// isOpened leaves out items only skipped over, which say nothing about what the reader likes.
const isOpened = `read = 1 AND id NOT IN (SELECT item_id FROM skipped)`

// unsent notes a press on item ?1 that a service is still to be sent. Until then, it wins over what
// the service says.
func unsent(kind, where string) string {
	return `INSERT OR REPLACE INTO unsent (item_id, kind) SELECT id, '` + kind + `' FROM items WHERE id = ?1 AND ` + where
}

const (
	isEntry      = `source IN ('feed', 'youtube')`
	isPodcast    = `source = 'podcast'`
	isStarrable  = `CASE source WHEN 'youtube' THEN watch = 'later' ELSE id IN (SELECT item_id FROM bookmarks WHERE wanted = 1) END`
	isUnlikeStar = isEntry + ` AND IFNULL((SELECT value FROM synced WHERE item_id = ?1 AND kind = 'star'), 0) != ` + isStarrable
)

// Press is a choice of the reader's that a service is still to be sent.
type Press struct {
	Number int64 // A later press on the same item has another.
	Item   int64
	Kind   string
	Entry  int64 // Its ID in Miniflux, or 0.
	Value  int   // What is chosen now, or an episode's position in seconds.
	Held   bool  // Whether the service already has it so.
}

// Rate keeps whether the reader likes an item: -1, 0 or 1. It stays here. Choosing neither is noted, so that being
// saved or in a playlist doesn't like the item again. For a video that is apart from what YouTube says of it.
func (s *Store) Rate(ctx context.Context, id int64, rating int) error {
	return s.together(ctx, func(exec execute) error { return rate(exec, id, rating) })
}

// LikeSaving likes an item and bookmarks it too, for Karakeep to be sent. Taking the like back leaves the bookmark.
func (s *Store) LikeSaving(ctx context.Context, id int64) error {
	return s.together(ctx, func(exec execute) error {
		if err := rate(exec, id, 1); err != nil {
			return err
		}
		return bookmark(exec, id)
	})
}

// LikeOpened likes an item whose comments were opened, unless the reader rated it or took their rating back.
func (s *Store) LikeOpened(ctx context.Context, id int64) error {
	return s.exec(ctx, `UPDATE items SET rating = 1 WHERE id = ? AND rating = 0 AND NOT `+isUnliked, id)
}

func rate(exec execute, id int64, rating int) error {
	if rating == 0 {
		if _, err := exec(`INSERT OR REPLACE INTO synced (item_id, kind, value, sent) SELECT id, CASE source WHEN 'youtube' THEN 'unliked' ELSE 'like' END, 0, 0 FROM items WHERE id = ?1 AND NOT `+isPodcast, id); err != nil {
			return err
		}
	}
	_, err := exec(`UPDATE items SET rating = ? WHERE id = ?`, rating, id)
	return err
}

// Watch keeps whether an item is in Queue as later, is watched, or is "".
func (s *Store) Watch(ctx context.Context, id int64, watch string) error {
	return s.press(ctx, `UPDATE items SET watch = ? WHERE id = ?`, id, watch, []string{
		unsent("later", "source != 'podcast'"), unsent("played", isPodcast), unsent("upnext", isPodcast), unsent("star", "source = 'youtube'"),
		`DELETE FROM moves WHERE list_id = 0 AND url IN (SELECT url FROM items WHERE id = ?1)`,
	})
}

// press makes a change the reader chose, with statements that note it for the services to be sent.
func (s *Store) press(ctx context.Context, change string, id int64, value any, statements []string) error {
	return s.together(ctx, func(exec execute) error {
		_, err := exec(change, value, id)
		for _, statement := range statements {
			if err == nil {
				_, err = exec(statement, id)
			}
		}
		return err
	})
}

// like goes with the reader's saving an item or adding a video to a playlist, as if they pressed Like too.
func like(exec execute, id int64) error {
	_, err := exec(`UPDATE items SET rating = 1 WHERE id = ? AND rating != 1`, id)
	return err
}

// SettleLikes likes the videos already in YouTube playlists, and forgets the ratings an earlier version was still to
// send to YouTube, but for that one was taken back.
func (s *Store) SettleLikes(ctx context.Context) error {
	return s.each(ctx, nil,
		`INSERT OR REPLACE INTO synced (item_id, kind, value, sent) SELECT id, 'unliked', 0, 0 FROM items JOIN unsent ON item_id = id WHERE kind = 'like' AND rating = 0`,
		`DELETE FROM unsent WHERE kind = 'like'`, likePlaylisted)
}

// Read marks an item as read by opening it, even if it was skipped over before.
func (s *Store) Read(ctx context.Context, id int64) error {
	return s.together(ctx, func(exec execute) error { return read(exec, id) })
}

func read(exec execute, ids ...int64) error {
	encoded, err := array(ids)
	if err != nil {
		return err
	}
	const these = `(SELECT value FROM json_each(?1))`
	for _, statement := range []string{
		`UPDATE items SET read = 1 WHERE id IN ` + these, `DELETE FROM skipped WHERE item_id IN ` + these,
		`INSERT OR REPLACE INTO unsent (item_id, kind) SELECT id, 'read' FROM items WHERE id IN ` + these + ` AND ` + isEntry,
	} {
		if _, err := exec(statement, encoded); err != nil {
			return err
		}
	}
	return nil
}

// Skip marks an unread item as read without opening it. Nothing reads batch, which older databases need.
func (s *Store) Skip(ctx context.Context, id int64) error {
	return s.each(ctx, []any{id}, `INSERT OR REPLACE INTO skipped (item_id, batch) SELECT id, 0 FROM items WHERE id = ?1 AND read = 0`,
		`UPDATE items SET read = 1 WHERE id = ?1`, unsent("read", isEntry))
}

// Unskip undoes a skip, unless the item was opened since.
func (s *Store) Unskip(ctx context.Context, id int64) error {
	return s.each(ctx, []any{id}, `UPDATE items SET read = 0 WHERE id IN (SELECT item_id FROM skipped WHERE item_id = ?1)`,
		`DELETE FROM skipped WHERE item_id = ?1`, unsent("read", isEntry))
}

// Presses are those of the kinds still to be sent, the oldest first. An episode Pocket Casts said nothing
// of has none of what can be chosen for it. A position is always sent, as it may have moved there since.
func (s *Store) Presses(ctx context.Context, kinds ...string) ([]Press, error) {
	encoded, err := array(kinds)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT number, id, u.kind, external_id, chosen, u.kind != 'position' AND IFNULL(value = chosen, u.kind IN ('played', 'starred', 'upnext') AND chosen = 0) FROM
		(SELECT number, id, kind, external_id, CASE kind WHEN 'read' THEN read
			WHEN 'played' THEN watch = 'watched' WHEN 'starred' THEN IFNULL((SELECT wanted FROM bookmarks WHERE item_id = id), 0) WHEN 'upnext' THEN watch = 'later'
			WHEN 'position' THEN IFNULL((SELECT position FROM episodes WHERE item_id = id), 0) ELSE `+isStarrable+` END AS chosen
		FROM unsent JOIN items ON id = item_id WHERE kind IN (SELECT value FROM json_each(?))) u
		LEFT JOIN synced ON synced.item_id = id AND synced.kind = u.kind ORDER BY number`, encoded)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var presses []Press
	for rows.Next() {
		var p Press
		var entry string
		if err := rows.Scan(&p.Number, &p.Item, &p.Kind, &entry, &p.Value, &p.Held); err != nil {
			return nil, err
		}
		p.Entry, _ = strconv.ParseInt(entry, 10, 64)
		presses = append(presses, p)
	}
	return presses, rows.Err()
}

// Told keeps that a service has these presses, unless the reader has pressed again since.
func (s *Store) Told(ctx context.Context, presses ...Press) error {
	return s.together(ctx, func(exec execute) error {
		for _, p := range presses {
			if _, err := exec(`INSERT OR REPLACE INTO synced (item_id, kind, value, sent) VALUES (?, ?, ?, ?)`, p.Item, p.Kind, p.Value, time.Now().Unix()); err != nil {
				return err
			}
			if _, err := exec(`DELETE FROM unsent WHERE number = ?`, p.Number); err != nil {
				return err
			}
		}
		return nil
	})
}

// saved bookmarks an item its service says is starred, and unsaved takes the bookmark off one that no longer is.
func saved(where string) string {
	return `INSERT INTO bookmarks (item_id, wanted, at) SELECT id, 1, CAST(unixepoch('subsec') * 1000 AS INTEGER) FROM items WHERE id = ?1 AND ` + where + ` AND ?2 IN (0, 1)
		ON CONFLICT (item_id) DO UPDATE SET wanted = 1, at = excluded.at, created = created = 1 WHERE wanted = 0`
}

func unsaved(where string) string {
	return `UPDATE bookmarks SET wanted = 0 WHERE item_id = ?1 AND item_id IN (SELECT id FROM items WHERE ` + where + `) AND ?2`
}

// takings are what to change here when a service says something new of item ?1. Without ?2, whether
// it was heard of before, only what the reader hasn't chosen otherwise changes.
var takings = map[string]map[int][]string{
	"read": {
		0: {`UPDATE items SET read = 0 WHERE id = ?1 AND ?2`, `DELETE FROM skipped WHERE item_id = ?1 AND ?2`},
		1: {`INSERT OR REPLACE INTO skipped (item_id, batch) SELECT id, 0 FROM items WHERE id = ?1 AND read = 0 AND ?2 IN (0, 1)`, `UPDATE items SET read = 1 WHERE id = ?1 AND ?2 IN (0, 1)`},
	},
	"star": {
		0: {`UPDATE items SET watch = '' WHERE id = ?1 AND source = 'youtube' AND watch = 'later' AND ?2`,
			unsaved("source = 'feed'")},
		1: {`UPDATE items SET watch = 'later' WHERE id = ?1 AND source = 'youtube' AND (watch = '' OR ?2)`,
			saved("source = 'feed'"), likeSaved + ` AND id = ?1 AND ?2 IN (0, 1)`},
	},
	"like": {
		-1: {`UPDATE items SET rating = -1 WHERE id = ?1 AND (rating = 0 AND NOT ` + isUnliked + ` OR ?2)`},
		0:  {`UPDATE items SET rating = 0 WHERE id = ?1 AND ?2`},
		1:  {`UPDATE items SET rating = 1 WHERE id = ?1 AND (rating = 0 AND NOT ` + isUnliked + ` OR ?2)`},
	},
	"played": {
		0: {`UPDATE items SET watch = '' WHERE id = ?1 AND watch = 'watched' AND ?2`},
		// Playing an episode takes it out of Up Next there too.
		1: {`UPDATE items SET watch = 'watched' WHERE id = ?1 AND ?2 IN (0, 1)`},
	},
	"starred": {
		0: {unsaved(isPodcast)},
		1: {saved(isPodcast)},
	},
	"upnext": {
		0: {`UPDATE items SET watch = '' WHERE id = ?1 AND watch = 'later' AND ?2`},
		1: {`UPDATE items SET watch = 'later' WHERE id = ?1 AND (watch = '' OR ?2)`},
	},
}

// Hear takes in what a service says of items, by their IDs. Only what it says differently from
// last time changes anything here, so the first time leaves what it doesn't have. It ignores
// answers about anything sent within grace, and a press still to be sent wins.
func (s *Store) Hear(ctx context.Context, kind string, grace time.Duration, values map[int64]int) (changed bool, err error) {
	if len(values) == 0 {
		return false, nil
	}
	settled := time.Now().Add(-grace).Unix()
	err = s.together(ctx, func(exec execute) error {
		for id, value := range values {
			known, err := exec(`UPDATE synced SET value = ?1 WHERE item_id = ?2 AND kind = ?3 AND value != ?1 AND sent <= ?4`, value, id, kind, settled)
			if err != nil {
				return err
			}
			if known == 0 {
				if value == 0 {
					continue
				}
				if added, err := exec(`INSERT OR IGNORE INTO synced (item_id, kind, value, sent) VALUES (?, ?, ?, 0)`, id, kind, value); err != nil {
					return err
				} else if added == 0 {
					continue
				}
			}
			// Counting a press by changing it to itself keeps to one kind of statement.
			if waiting, err := exec(`UPDATE unsent SET kind = kind WHERE item_id = ? AND kind = ?`, id, kind); err != nil {
				return err
			} else if waiting > 0 {
				continue
			}
			for _, statement := range takings[kind][value] {
				if _, err := exec(statement, id, known); err != nil {
					return err
				}
			}
			changed = true
		}
		return nil
	})
	return changed, err
}

// Latest is the number of the last press, to tell those made since.
func (s *Store) Latest(ctx context.Context) (number int64, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT IFNULL(MAX(number), 0) FROM unsent`).Scan(&number)
	return number, err
}

// Drop forgets a press that a service would refuse again. It still counts here.
func (s *Store) Drop(ctx context.Context, p Press) error {
	return s.exec(ctx, `DELETE FROM unsent WHERE number = ?`, p.Number)
}

// Heard are the items a service last said had something.
func (s *Store) Heard(ctx context.Context, kind string) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT item_id FROM synced WHERE kind = ? AND value = 1`, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// Refuse keeps that a service wouldn't add an item to a list, which may be full, or to the Today playlist
// or Up Next for QueueOwn.
func (s *Store) Refuse(ctx context.Context, list int64, url string, full bool) error {
	return s.exec(ctx, `INSERT OR REPLACE INTO refusals (list_id, url, is_full, at) VALUES (?, ?, ?, ?)`, list, url, full, time.Now().Unix())
}

// Accept forgets that a service wouldn't take an item into Queue.
func (s *Store) Accept(ctx context.Context, url string) error {
	return s.exec(ctx, `DELETE FROM refusals WHERE list_id = 0 AND url = ?`, url)
}

// Refused says which videos or episodes a service wouldn't add to a list: all those still in Queue, or
// a playlist's of the last week.
func (s *Store) Refused(ctx context.Context, source string, list int64) ([]string, error) {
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
