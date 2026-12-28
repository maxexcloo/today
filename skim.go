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
	if err := s.exec(ctx, `UPDATE items SET read = 1 WHERE id = ?`, id); err != nil {
		return err
	}
	return s.exec(ctx, `DELETE FROM skipped WHERE item_id = ?`, id)
}

// skip marks an unread item as read without opening it. Nothing reads batch, which older databases need.
func (s *store) skip(ctx context.Context, id int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO skipped (item_id, batch) SELECT id, 0 FROM items WHERE id = ? AND read = 0`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE items SET read = 1 WHERE id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// unskip undoes a skip, unless the item was opened since.
func (s *store) unskip(ctx context.Context, id int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE items SET read = 0 WHERE id IN (SELECT item_id FROM skipped WHERE item_id = ?)`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM skipped WHERE item_id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// mark changes whether an item is read, then tells Miniflux.
func (a *app) mark(change func(context.Context, int64) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		i, err := a.store.item(r.Context(), id)
		if err == nil {
			err = change(r.Context(), id)
		}
		if err != nil {
			fail(w, err)
			return
		}
		go a.sendRead(i)
		changed(w, r, id)
	}
}

// sendRead tells Miniflux whether its entry is read. It sends what is held now, one call at a
// time, so an undo can't be overtaken by the change it undoes.
func (a *app) sendRead(i item) {
	if a.miniflux == nil || i.Source != "feed" && i.Source != "youtube" {
		return
	}
	a.reading.Lock()
	defer a.reading.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	now, err := a.store.item(ctx, i.ID)
	if err != nil {
		log.Printf("Mark read in Miniflux: %v", err)
		return
	}
	status := "unread"
	if now.Read {
		status = "read"
	}
	entry, _ := strconv.ParseInt(i.ExternalID, 10, 64)
	if err := a.miniflux.call(ctx, http.MethodPut, "/entries", map[string]any{"entry_ids": []int64{entry}, "status": status}, nil); err != nil {
		log.Printf("Mark %s in Miniflux: %v", status, err)
	}
}

// cameFrom is the page here that a form was sent from.
func cameFrom(r *http.Request) *url.URL {
	if from, err := url.Parse(r.Referer()); err == nil && from.Host == r.Host {
		return &url.URL{Path: from.Path, RawQuery: from.RawQuery}
	}
	return &url.URL{Path: "/"}
}
