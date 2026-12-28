package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"
)

// readEvery is how often each service with lists is read. The reader's changes are sent at once.
var readEvery = map[string]time.Duration{"karakeep": 5 * time.Minute, "podcast": 10 * time.Minute, "youtube": 10 * time.Minute}

// settles is how long YouTube can take to show a change sent to it. Pocket Casts is given as long.
const settles = 5 * time.Minute

// until is how long to wait for the next reading, which one that just failed also waits for.
func until(read time.Time, every time.Duration) time.Duration {
	if left := time.Until(read.Add(every)); left > 0 {
		return left
	}
	return every
}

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

// execute runs a statement in a transaction and gives how many rows it changed.
type execute = func(query string, args ...any) (int64, error)

// together runs statements in one transaction. The first must write, so that it waits for others'.
func (s *store) together(ctx context.Context, run func(exec execute) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := run(func(query string, args ...any) (int64, error) {
		result, err := tx.ExecContext(ctx, query, args...)
		if err != nil {
			return 0, err
		}
		return result.RowsAffected()
	}); err != nil {
		return err
	}
	return tx.Commit()
}

// each runs statements that take only an item's ID in one transaction.
func (s *store) each(ctx context.Context, id int64, statements ...string) error {
	return s.together(ctx, func(exec func(string, ...any) (int64, error)) error {
		for _, statement := range statements {
			if _, err := exec(statement, id); err != nil {
				return err
			}
		}
		return nil
	})
}

// press sets a column of an item to what the reader chose, for the services to be sent.
func (a *app) press(ctx context.Context, id int64, column string, value any) error {
	statements := []string{unsent("later", "source != 'podcast'"), unsent("played", isPodcast), unsent("upnext", isPodcast), unsent("star", "source = 'youtube'"), `DELETE FROM moves WHERE list_id = 0 AND url IN (SELECT url FROM items WHERE id = ?1)`}
	if column == "rating" {
		statements = []string{unsent("starred", isPodcast)}
		if a.youtube != nil {
			statements = append(statements, unsent("like", "source = 'youtube'"))
		}
	}
	if err := a.store.together(ctx, func(exec func(string, ...any) (int64, error)) error {
		_, err := exec(`UPDATE items SET `+column+` = ? WHERE id = ?`, value, id)
		for _, statement := range statements {
			if err == nil {
				_, err = exec(statement, id)
			}
		}
		return err
	}); err != nil {
		return err
	}
	a.syncMedia()
	go a.sendPresses()
	return nil
}

// syncMedia has YouTube and Pocket Casts sent what was pressed.
func (a *app) syncMedia() {
	if a.youtube != nil {
		a.youtube.sync()
	}
	if a.podcasts != nil {
		a.podcasts.sync()
	}
}

// like goes with the reader's saving an item, as if they pressed Like too. One already liked isn't sent again.
func (a *app) like(exec execute, id int64) error {
	liked, err := exec(`UPDATE items SET rating = 1 WHERE id = ? AND rating != 1`, id)
	if err == nil && liked > 0 && a.youtube != nil {
		_, err = exec(unsent("like", "source = 'youtube'"), id)
	}
	if err == nil && liked > 0 {
		_, err = exec(unsent("starred", isPodcast), id)
	}
	return err
}

// press is a choice of the reader's that a service is still to be sent.
type press struct {
	Number int64 // A later press on the same item has another.
	Item   int64
	Kind   string
	Entry  int64 // Its ID in Miniflux, or 0.
	Video  string
	Value  int  // What is chosen now.
	Held   bool // Whether the service already has it so.
}

// presses are those of the kinds still to be sent, the oldest first. An episode Pocket Casts said nothing
// of has none of what can be chosen for it.
func (s *store) presses(ctx context.Context, kinds ...string) ([]press, error) {
	encoded, err := json.Marshal(kinds)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT number, id, u.kind, external_id, url, chosen, IFNULL(value = chosen, u.kind IN ('played', 'starred', 'upnext') AND chosen = 0) FROM
		(SELECT number, id, kind, external_id, url, CASE kind WHEN 'read' THEN read WHEN 'like' THEN rating
			WHEN 'played' THEN watch = 'watched' WHEN 'starred' THEN rating = 1 WHEN 'upnext' THEN watch = 'later' ELSE `+isStarrable+` END AS chosen
		FROM unsent JOIN items ON id = item_id WHERE kind IN (SELECT value FROM json_each(?))) u
		LEFT JOIN synced ON synced.item_id = id AND synced.kind = u.kind ORDER BY number`, string(encoded))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var presses []press
	for rows.Next() {
		var p press
		var entry, url string
		if err := rows.Scan(&p.Number, &p.Item, &p.Kind, &entry, &url, &p.Value, &p.Held); err != nil {
			return nil, err
		}
		p.Entry, _ = strconv.ParseInt(entry, 10, 64)
		p.Video = item{URL: url}.Video()
		presses = append(presses, p)
	}
	return presses, rows.Err()
}

// told keeps that a service has these presses, unless the reader has pressed again since.
func (s *store) told(ctx context.Context, presses ...press) error {
	return s.together(ctx, func(exec func(string, ...any) (int64, error)) error {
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

// takings are what to change here when a service says something new of item ?1. Without ?2, whether
// it was heard of before, only what the reader hasn't chosen otherwise changes.
var takings = map[string]map[int][]string{
	"read": {
		0: {`UPDATE items SET read = 0 WHERE id = ?1 AND ?2`, `DELETE FROM skipped WHERE item_id = ?1 AND ?2`},
		1: {`INSERT OR REPLACE INTO skipped (item_id, batch) SELECT id, 0 FROM items WHERE id = ?1 AND read = 0 AND ?2 IN (0, 1)`, `UPDATE items SET read = 1 WHERE id = ?1 AND ?2 IN (0, 1)`},
	},
	"star": {
		0: {`UPDATE items SET watch = '' WHERE id = ?1 AND source = 'youtube' AND watch = 'later' AND ?2`,
			`UPDATE bookmarks SET wanted = 0 WHERE item_id = ?1 AND item_id IN (SELECT id FROM items WHERE source = 'feed') AND ?2`},
		1: {`UPDATE items SET watch = 'later' WHERE id = ?1 AND source = 'youtube' AND (watch = '' OR ?2)`,
			`INSERT INTO bookmarks (item_id, wanted, at) SELECT id, 1, CAST(unixepoch('subsec') * 1000 AS INTEGER) FROM items WHERE id = ?1 AND source = 'feed' AND ?2 IN (0, 1)
			ON CONFLICT (item_id) DO UPDATE SET wanted = 1, at = excluded.at, created = created = 1 WHERE wanted = 0`},
	},
	"like": {
		-1: {`UPDATE items SET rating = -1 WHERE id = ?1 AND (rating = 0 OR ?2)`},
		0:  {`UPDATE items SET rating = 0 WHERE id = ?1 AND ?2`},
		1:  {`UPDATE items SET rating = 1 WHERE id = ?1 AND (rating = 0 OR ?2)`},
	},
	"played": {
		0: {`UPDATE items SET watch = '' WHERE id = ?1 AND watch = 'watched' AND ?2`},
		// Playing an episode takes it out of Up Next there too.
		1: {`UPDATE items SET watch = 'watched' WHERE id = ?1 AND ?2 IN (0, 1)`},
	},
	"starred": {
		0: {`UPDATE items SET rating = 0 WHERE id = ?1 AND rating = 1 AND ?2`},
		1: {`UPDATE items SET rating = 1 WHERE id = ?1 AND (rating = 0 OR ?2)`},
	},
	"upnext": {
		0: {`UPDATE items SET watch = '' WHERE id = ?1 AND watch = 'later' AND ?2`},
		1: {`UPDATE items SET watch = 'later' WHERE id = ?1 AND (watch = '' OR ?2)`},
	},
}

// hear takes in what a service says of items, by their IDs. Only what it says differently from
// last time changes anything here, so the first time leaves what it doesn't have. It ignores
// answers about anything sent within grace, and a press still to be sent wins.
func (s *store) hear(ctx context.Context, kind string, grace time.Duration, values map[int64]int) (changed bool, err error) {
	if len(values) == 0 {
		return false, nil
	}
	settled := time.Now().Add(-grace).Unix()
	err = s.together(ctx, func(exec func(string, ...any) (int64, error)) error {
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

// latest is the number of the last press, to tell those made since.
func (s *store) latest(ctx context.Context) (number int64, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT IFNULL(MAX(number), 0) FROM unsent`).Scan(&number)
	return number, err
}

func isStatus(err error, code int) bool {
	var status *statusError
	return errors.As(err, &status) && status.code == code
}

// tellMiniflux sends the presses it doesn't have yet. The caller holds a.reading.
func (a *app) tellMiniflux(ctx context.Context) error {
	presses, err := a.store.presses(ctx, "read", "star")
	if err != nil {
		return err
	}
	type choice struct {
		kind  string
		value int
	}
	batches := map[choice][]press{}
	for _, p := range presses {
		if p.Entry != 0 {
			batches[choice{p.Kind, p.Value}] = append(batches[choice{p.Kind, p.Value}], p)
		}
	}
	var failed error
	for chosen, batch := range batches {
		var entries []int64
		for _, p := range batch {
			entries = append(entries, p.Entry)
		}
		update := object{"entry_ids": entries}
		if chosen.kind == "star" {
			update["starred"] = chosen.value == 1
		} else {
			update["status"] = map[int]string{0: "unread", 1: "read"}[chosen.value]
		}
		err := a.miniflux.call(ctx, http.MethodPut, "/entries", update, nil)
		if err == nil {
			err = a.store.told(ctx, batch...)
		}
		failed = errors.Join(failed, err)
	}
	return failed
}
