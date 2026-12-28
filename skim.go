package main

import (
	"context"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// isOpened leaves out items only skipped over, which say nothing about what the reader likes.
const isOpened = `read = 1 AND id NOT IN (SELECT item_id FROM skipped)`

// open marks an item as read by opening it, even if it was skipped over before.
func (s *store) open(ctx context.Context, id int64) error {
	return s.each(ctx, id, `UPDATE items SET read = 1 WHERE id = ?1`, `DELETE FROM skipped WHERE item_id = ?1`, queue("read", isEntry))
}

// skip marks an unread item as read without opening it. Nothing reads batch, which older databases need.
func (s *store) skip(ctx context.Context, id int64) error {
	return s.each(ctx, id, `INSERT OR REPLACE INTO skipped (item_id, batch) SELECT id, 0 FROM items WHERE id = ?1 AND read = 0`,
		`UPDATE items SET read = 1 WHERE id = ?1`, queue("read", isEntry))
}

// unskip undoes a skip, unless the item was opened since.
func (s *store) unskip(ctx context.Context, id int64) error {
	return s.each(ctx, id, `UPDATE items SET read = 0 WHERE id IN (SELECT item_id FROM skipped WHERE item_id = ?1)`,
		`DELETE FROM skipped WHERE item_id = ?1`, queue("read", isEntry))
}

// mark changes whether an item is read, then tells Miniflux.
func (a *app) mark(change func(context.Context, int64) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		_, err := a.store.item(r.Context(), id)
		if err == nil {
			err = change(r.Context(), id)
		}
		if err != nil {
			fail(w, err)
			return
		}
		go a.sendPresses()
		changed(w, r, id)
	}
}

// sendPresses tells Miniflux what was pressed, one call at a time, so an undo can't be overtaken by
// the change it undoes. What fails is sent again with the next update.
func (a *app) sendPresses() {
	if a.miniflux == nil {
		return
	}
	a.reading.Lock()
	defer a.reading.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := a.tellMiniflux(ctx); err != nil {
		log.Printf("Miniflux: %v", err)
	}
}

// cameFrom is the page here that a form was sent from.
func cameFrom(r *http.Request) *url.URL {
	if from, err := url.Parse(r.Referer()); err == nil && from.Host == r.Host {
		return &url.URL{Path: from.Path, RawQuery: from.RawQuery}
	}
	return &url.URL{Path: "/"}
}
