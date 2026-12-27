package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"
)

type karakeep struct {
	client   *http.Client
	key, url string
	kick     chan struct{}
}

func newKarakeep(client *http.Client, key, url string) *karakeep {
	return &karakeep{client: client, key: key, url: url, kick: make(chan struct{}, 1)}
}

// sync asks for a sync soon; one already waiting covers it.
func (k *karakeep) sync() {
	select {
	case k.kick <- struct{}{}:
	default:
	}
}

func (k *karakeep) call(ctx context.Context, method, path string, body, into any) error {
	content, err := request(ctx, k.client, method, k.url+"/api/v1/bookmarks"+path, http.Header{"Authorization": {"Bearer " + k.key}}, body)
	if err != nil || into == nil {
		return err
	}
	return json.Unmarshal(content, into)
}

// bookmark keeps the reader's choice, for syncKarakeep to carry out.
func (a *app) bookmark(w http.ResponseWriter, r *http.Request) {
	value := r.FormValue("value")
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if value != "0" && value != "1" || err != nil {
		http.Error(w, "Bad request", http.StatusBadRequest)
		return
	}
	_, err = a.store.item(r.Context(), id)
	if err == nil && value == "1" {
		err = a.store.exec(r.Context(), `INSERT INTO bookmarks (item_id, wanted, at) VALUES (?, 1, ?)
			ON CONFLICT (item_id) DO UPDATE SET wanted = 1, at = excluded.at WHERE wanted = 0`, id, time.Now().UnixMilli())
	} else if err == nil {
		err = a.store.exec(r.Context(), `UPDATE bookmarks SET wanted = 0 WHERE item_id = ?`, id)
	}
	if err != nil {
		fail(w, err)
		return
	}
	a.karakeep.sync()
	changed(w, r, id)
}

// bookmarked are the items bookmarked here, newest bookmark first.
func (a *app) bookmarked(ctx context.Context) ([]item, error) {
	items, err := a.store.items(ctx, isBookmarked)
	slices.SortStableFunc(items, func(x, y item) int { return cmp.Compare(y.Bookmarked, x.Bookmarked) })
	return items, err
}

func (a *app) syncKarakeep(ctx context.Context) {
	for {
		if err := a.syncBookmarks(ctx); err != nil && ctx.Err() == nil {
			log.Printf("Karakeep: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-a.karakeep.kick:
		case <-time.After(5 * time.Minute):
		}
	}
}

// syncBookmarks adds bookmarks Karakeep doesn't have yet and deletes ones no longer wanted.
func (a *app) syncBookmarks(ctx context.Context) error {
	items, err := a.store.items(ctx, "id IN (SELECT item_id FROM bookmarks WHERE wanted != (bookmark_id != ''))")
	if err != nil {
		return err
	}
	var failed error
	for _, i := range items {
		if i.Bookmarked != 0 {
			err = a.addBookmark(ctx, i)
		} else {
			err = a.removeBookmark(ctx, i)
		}
		var status *statusError
		if err != nil && !errors.As(err, &status) {
			return err
		}
		failed = cmp.Or(failed, err) // A link Karakeep refuses must not hold up the rest.
	}
	return failed
}

func (a *app) addBookmark(ctx context.Context, i item) error {
	// Posting a link Karakeep already has would retitle, unarchive and redate it, so look first.
	var held struct{ BookmarkID string }
	if err := a.karakeep.call(ctx, http.MethodGet, "/check-url?url="+url.QueryEscape(i.URL), nil, &held); err != nil {
		return err
	}
	if held.BookmarkID == "" {
		var added struct {
			ID            string
			AlreadyExists bool
		}
		if err := a.karakeep.call(ctx, http.MethodPost, "", map[string]string{"type": "link", "title": i.Title, "url": i.URL}, &added); err != nil {
			return err
		}
		if !added.AlreadyExists {
			return a.store.exec(ctx, `UPDATE bookmarks SET bookmark_id = ?, created = 1 WHERE item_id = ?`, added.ID, i.ID)
		}
		held.BookmarkID = added.ID
	}
	// Another item with the same link may have created it.
	return a.store.exec(ctx, `UPDATE bookmarks SET bookmark_id = ?1,
		created = EXISTS (SELECT 1 FROM bookmarks WHERE bookmark_id = ?1 AND created = 1) WHERE item_id = ?2`, held.BookmarkID, i.ID)
}

// removeBookmark deletes an item's bookmark if it was created here and no other item shares it.
func (a *app) removeBookmark(ctx context.Context, i item) error {
	var id string
	var unneeded bool
	if err := a.store.db.QueryRowContext(ctx, `SELECT bookmark_id, created = 1 AND NOT EXISTS
		(SELECT 1 FROM bookmarks other WHERE other.bookmark_id = mine.bookmark_id AND other.wanted = 1)
		FROM bookmarks mine WHERE item_id = ?`, i.ID).Scan(&id, &unneeded); err != nil {
		return err
	}
	if unneeded {
		err := a.karakeep.call(ctx, http.MethodDelete, "/"+url.PathEscape(id), nil, nil)
		var status *statusError
		if errors.As(err, &status) && status.code == http.StatusNotFound {
			// Already deleted there, unless a proxy answered because Karakeep is down.
			err = a.karakeep.call(ctx, http.MethodGet, "/check-url?url="+url.QueryEscape(i.URL), nil, nil)
		}
		if err != nil {
			return err
		}
	}
	return a.store.exec(ctx, `UPDATE bookmarks SET bookmark_id = '', created = 0 WHERE item_id = ?`, i.ID)
}
