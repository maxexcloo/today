package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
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

// skip marks the unread items among some as read without opening them, as a batch to undo.
func (s *store) skip(ctx context.Context, ids []int64, batch int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO skipped SELECT id, ? FROM items WHERE id = ? AND read = 0`, batch, id); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE items SET read = 1 WHERE id IN (SELECT item_id FROM skipped WHERE batch = ?)`, batch); err != nil {
		return err
	}
	return tx.Commit()
}

// unskip undoes a batch, except for any items opened since.
func (s *store) unskip(ctx context.Context, batch int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE items SET read = 0 WHERE id IN (SELECT item_id FROM skipped WHERE batch = ?)`, batch); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM skipped WHERE batch = ?`, batch); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *store) skipped(ctx context.Context, batch int64) ([]item, error) {
	return s.items(ctx, "id IN (SELECT item_id FROM skipped WHERE batch = ?)", batch)
}

func (a *app) open(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	i, err := a.store.item(r.Context(), id)
	if err == nil {
		err = a.store.open(r.Context(), id)
	}
	if err != nil {
		fail(w, err)
		return
	}
	go a.sendRead([]item{i})
	changed(w, r, id)
}

// skip marks a story and those above it on the page as read. The page says which it showed, as
// newer ones may have arrived since. The script gets the batch to undo; without it, go back to a
// page that offers to.
func (a *app) skip(w http.ResponseWriter, r *http.Request) {
	shown := strings.Split(r.FormValue("ids"), ",")
	last := slices.Index(shown, r.FormValue("to"))
	var ids []int64
	for _, each := range shown[:last+1] {
		id, err := strconv.ParseInt(each, 10, 64)
		if err != nil {
			last = -1
			break
		}
		ids = append(ids, id)
	}
	if last < 0 {
		http.Error(w, "Bad request", http.StatusBadRequest)
		return
	}
	batch := time.Now().UnixNano()
	err := a.store.skip(r.Context(), ids, batch)
	var items []item
	if err == nil {
		items, err = a.store.skipped(r.Context(), batch)
	}
	if err != nil {
		fail(w, err)
		return
	}
	go a.sendRead(items)
	if r.Header.Get("Sec-Fetch-Dest") == "empty" {
		fmt.Fprint(w, batch)
		return
	}
	back := cameFrom(r)
	query := back.Query()
	query.Set("skipped", itoa(batch))
	back.RawQuery, back.Fragment = query.Encode(), r.FormValue("to")
	http.Redirect(w, r, back.String(), http.StatusSeeOther)
}

func (a *app) unskip(w http.ResponseWriter, r *http.Request) {
	batch, _ := strconv.ParseInt(r.FormValue("batch"), 10, 64)
	items, err := a.store.skipped(r.Context(), batch)
	if err == nil {
		err = a.store.unskip(r.Context(), batch)
	}
	if err != nil {
		fail(w, err)
		return
	}
	go a.sendRead(items)
	if r.Header.Get("Sec-Fetch-Dest") == "empty" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	back := cameFrom(r)
	query := back.Query()
	query.Del("skipped")
	back.RawQuery = query.Encode()
	http.Redirect(w, r, back.String(), http.StatusSeeOther)
}

// sendRead tells Miniflux whether its entries are read. It sends what is held now, one call at a
// time, so an undo can't be overtaken by the change it undoes.
func (a *app) sendRead(items []item) {
	if a.miniflux == nil {
		return
	}
	a.reading.Lock()
	defer a.reading.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	entries := map[string][]int64{}
	for _, i := range items {
		if i.Source != "feed" && i.Source != "youtube" {
			continue
		}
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
		entries[status] = append(entries[status], entry)
	}
	for status, ids := range entries {
		if err := a.miniflux.call(ctx, http.MethodPut, "/entries", map[string]any{"entry_ids": ids, "status": status}, nil); err != nil {
			log.Printf("Mark %s in Miniflux: %v", status, err)
		}
	}
}

// cameFrom is the page here that a form was sent from.
func cameFrom(r *http.Request) *url.URL {
	if from, err := url.Parse(r.Referer()); err == nil && from.Host == r.Host {
		return &url.URL{Path: from.Path, RawQuery: from.RawQuery}
	}
	return &url.URL{Path: "/"}
}

// skimmed is what a page needs to mark its items as read, and to undo what was just marked.
type skimmed struct {
	Batch   int64
	IDs     string // The items shown, in order.
	Skipped int    // How many the batch in the address holds.
}

func (a *app) skim(r *http.Request, groups []group) (skimmed, error) {
	var ids []string
	for _, g := range groups {
		for _, c := range g.Cards {
			if c.ID != 0 {
				ids = append(ids, itoa(c.ID))
			}
		}
	}
	batch, _ := strconv.ParseInt(r.URL.Query().Get("skipped"), 10, 64)
	items, err := a.store.skipped(r.Context(), batch)
	return skimmed{batch, strings.Join(ids, ","), len(items)}, err
}
