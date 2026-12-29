package store

import (
	"context"
	"database/sql"
	"encoding/json"
)

// tabsItem is the setting for the last item that every tab was looked up for.
const tabsItem = "karakeep-tabs-item"

// OpenTabs marks the items whose links or comments are open in browser tabs as opened, and gives how many. Each tab
// counts once for an item: a new one for every item here, and one seen before only for items that came since. So
// one marked as unread afterwards stays so.
func (s *Store) OpenTabs(ctx context.Context, tabs []Entry) (opened int, err error) {
	links := map[string]string{}
	for _, t := range tabs {
		links[t.Key] = t.URL
	}
	encoded, err := json.Marshal(links)
	if err != nil {
		return 0, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	fresh, err := pages(tx.QueryContext(ctx, `INSERT INTO tabs SELECT key, value FROM json_each(?) WHERE TRUE ON CONFLICT DO NOTHING RETURNING url`, string(encoded)))
	if err != nil {
		return 0, err
	}
	var seen, last int64
	if err := tx.QueryRowContext(ctx, `SELECT IFNULL((SELECT CAST(value AS INTEGER) FROM settings WHERE name = ?), 0), IFNULL((SELECT MAX(id) FROM items), 0)`, tabsItem).Scan(&seen, &last); err != nil {
		return 0, err
	}
	from, all := seen, fresh
	if len(fresh) > 0 {
		from = 0
	}
	if last > seen {
		if all, err = pages(tx.QueryContext(ctx, `SELECT url FROM tabs`)); err != nil {
			return 0, err
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT id, url, discussion_url FROM items WHERE id > ? AND NOT (`+isOpened+`)`, from)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		var link, comments string
		if err := rows.Scan(&id, &link, &comments); err != nil {
			return 0, err
		}
		open := fresh
		if id > seen {
			open = all
		}
		if open[pageOf(link)] || open[pageOf(comments)] {
			ids = append(ids, id)
		}
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	exec := executes(ctx, tx)
	if len(ids) > 0 {
		if err := read(exec, ids...); err != nil {
			return 0, err
		}
	}
	if last > seen {
		if _, err := exec(`INSERT OR REPLACE INTO settings VALUES (?, ?)`, tabsItem, itoa(last)); err != nil {
			return 0, err
		}
	}
	return len(ids), tx.Commit()
}

// pages are the addresses a query gives, each in its one form.
func pages(rows *sql.Rows, err error) (map[string]bool, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	found := map[string]bool{}
	for rows.Next() {
		var address string
		if err := rows.Scan(&address); err != nil {
			return nil, err
		}
		if page := pageOf(address); page != "" { // As items without comments have none.
			found[page] = true
		}
	}
	return found, rows.Err()
}
