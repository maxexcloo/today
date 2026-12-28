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
	content, err := request(ctx, k.client, method, k.url+"/api/v1"+path, http.Header{"Authorization": {"Bearer " + k.key}}, body)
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
		err = a.store.bookmark(r.Context(), id)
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

// bookmarked is everything bookmarked here or in a Karakeep list, each address once and the newest
// bookmark first. Entries that aren't items here have no ID.
func (a *app) bookmarked(ctx context.Context) ([]item, error) {
	items, err := a.store.items(ctx, isBookmarked+` OR source != 'youtube' AND url IN
		(SELECT url FROM `+held+` JOIN lists ON lists.id = list_id WHERE service = 'karakeep')`)
	if err != nil {
		return nil, err
	}
	rows, err := a.store.db.QueryContext(ctx, `SELECT url, entries.title, section, MAX(at) FROM entries JOIN lists ON lists.id = list_id
		WHERE service = 'karakeep' AND (list_id, url) NOT IN (SELECT list_id, url FROM changes WHERE wanted = 0) GROUP BY url`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	added := map[string]int64{}
	for rows.Next() {
		i := item{Source: "feed"}
		var at int64
		if err := rows.Scan(&i.URL, &i.Title, &i.Section, &at); err != nil {
			return nil, err
		}
		i.At, added[i.URL] = time.Unix(at, 0), at
		items = append(items, i)
	}
	// Of those with the same address, keep one bookmarked here, or else an item over an entry.
	slices.SortStableFunc(items, func(x, y item) int { return cmp.Compare(y.Bookmarked, x.Bookmarked) })
	seen := map[string]bool{}
	items = slices.DeleteFunc(items, func(i item) bool {
		again := seen[i.URL]
		seen[i.URL] = true
		return again
	})
	when := func(i item) int64 { return cmp.Or(i.Bookmarked/1000, added[i.URL], i.At.Unix()) }
	slices.SortStableFunc(items, func(x, y item) int { return cmp.Compare(when(y), when(x)) })
	return items, rows.Err()
}

func (a *app) syncKarakeep(ctx context.Context) {
	var read time.Time
	for {
		// Lists go first, so that a bookmark is kept if one is about to hold it.
		if err := errors.Join(a.syncLists(ctx, "karakeep", karakeepLists{a}, &read), a.syncBookmarks(ctx)); err != nil && ctx.Err() == nil {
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
	held, err := a.karakeep.bookmarkID(ctx, i.URL)
	if err != nil {
		return err
	}
	if held == "" {
		var added struct {
			ID            string
			AlreadyExists bool
		}
		body := map[string]string{"type": "link", "title": i.Title, "url": i.URL}
		if i.Title == i.URL {
			delete(body, "title") // Karakeep finds one itself.
		}
		if err := a.karakeep.call(ctx, http.MethodPost, "/bookmarks", body, &added); err != nil {
			return err
		}
		if !added.AlreadyExists {
			return a.store.exec(ctx, `UPDATE bookmarks SET bookmark_id = ?, created = 1 WHERE item_id = ?`, added.ID, i.ID)
		}
		held = added.ID
	}
	// Another item with the same link may have created it.
	return a.store.exec(ctx, `UPDATE bookmarks SET bookmark_id = ?1,
		created = EXISTS (SELECT 1 FROM bookmarks WHERE bookmark_id = ?1 AND created = 1) WHERE item_id = ?2`, held, i.ID)
}

// removeBookmark deletes an item's bookmark if it was created here, no other item shares it and no
// list holds it, as deleting it would take it out of its lists.
func (a *app) removeBookmark(ctx context.Context, i item) error {
	var id string
	var unneeded bool
	if err := a.store.db.QueryRowContext(ctx, `SELECT bookmark_id, created = 1 AND NOT EXISTS
		(SELECT 1 FROM bookmarks other WHERE other.bookmark_id = mine.bookmark_id AND other.wanted = 1)
		AND NOT EXISTS (SELECT 1 FROM changes WHERE url = ? AND wanted = 1)
		FROM bookmarks mine WHERE item_id = ?`, i.URL, i.ID).Scan(&id, &unneeded); err != nil {
		return err
	}
	if unneeded {
		lists, err := a.karakeep.listsHolding(ctx, id)
		if err == nil && len(lists) == 0 {
			err = a.karakeep.call(ctx, http.MethodDelete, "/bookmarks/"+url.PathEscape(id), nil, nil)
		}
		if err := a.karakeep.gone(ctx, err, i.URL); err != nil {
			return err
		}
	}
	return a.store.exec(ctx, `UPDATE bookmarks SET bookmark_id = '', created = 0 WHERE item_id = ?`, i.ID)
}

// gone clears a not found error if Karakeep is up, as a proxy may answer for it while it is down.
func (k *karakeep) gone(ctx context.Context, err error, link string) error {
	var status *statusError
	if errors.As(err, &status) && status.code == http.StatusNotFound {
		_, err = k.bookmarkID(ctx, link)
	}
	return err
}

// bookmarkID is the bookmark Karakeep has for an address, or "".
func (k *karakeep) bookmarkID(ctx context.Context, link string) (string, error) {
	var held struct{ BookmarkID string }
	err := k.call(ctx, http.MethodGet, "/bookmarks/check-url?url="+url.QueryEscape(link), nil, &held)
	return held.BookmarkID, err
}

type karakeepList struct {
	ID, Name, Type, ParentID, UserRole string
}

// listsHolding are the manual lists holding a bookmark.
func (k *karakeep) listsHolding(ctx context.Context, id string) ([]karakeepList, error) {
	var found struct{ Lists []karakeepList }
	err := k.call(ctx, http.MethodGet, "/bookmarks/"+url.PathEscape(id)+"/lists", nil, &found)
	return found.Lists, err
}

// karakeepLists are the reader's Karakeep lists. An entry's key is its bookmark's ID.
type karakeepLists struct{ *app }

func (k karakeepLists) lists(ctx context.Context) ([]list, error) {
	var found struct{ Lists []karakeepList }
	if err := k.karakeep.call(ctx, http.MethodGet, "/lists", nil, &found); err != nil {
		return nil, err
	}
	byID := map[string]karakeepList{}
	for _, l := range found.Lists {
		byID[l.ID] = l
	}
	var lists []list
	for _, l := range found.Lists {
		parents := ""
		for p, depth := byID[l.ParentID], 0; p.ID != "" && depth < 10; p, depth = byID[p.ParentID], depth+1 {
			parents = p.Name + " / " + parents
		}
		lists = append(lists, list{
			Remote: l.ID, Parent: l.ParentID, Parents: parents, Title: l.Name, Size: -1, Owned: l.UserRole == "owner",
			Editable: l.Type == "manual" && (l.UserRole == "owner" || l.UserRole == "editor"),
		})
	}
	return lists, nil
}

func (k karakeepLists) entries(ctx context.Context, remote string) ([]entry, error) {
	var entries []entry
	for cursor := ""; ; {
		var page struct {
			Bookmarks []struct {
				ID, Title string
				CreatedAt time.Time
				Content   struct{ Title, Type, URL string }
			}
			NextCursor string
		}
		path := "/lists/" + url.PathEscape(remote) + "/bookmarks?limit=100"
		if cursor != "" {
			path += "&cursor=" + url.QueryEscape(cursor)
		}
		if err := k.karakeep.call(ctx, http.MethodGet, path, nil, &page); err != nil {
			return nil, err
		}
		for _, b := range page.Bookmarks {
			if b.Content.Type == "link" {
				entries = append(entries, entry{
					Key: b.ID, URL: b.Content.URL, Title: cmp.Or(b.Title, b.Content.Title, b.Content.URL), Section: domain(b.Content.URL), At: b.CreatedAt,
				})
			}
		}
		if cursor = page.NextCursor; cursor == "" {
			return entries, nil
		}
	}
}

func (k karakeepLists) create(ctx context.Context, title string) (string, error) {
	var made struct{ ID string }
	err := k.karakeep.call(ctx, http.MethodPost, "/lists", map[string]string{"name": title, "icon": "📋"}, &made)
	return made.ID, err
}

func (k karakeepLists) rename(ctx context.Context, remote, title string) error {
	return k.karakeep.call(ctx, http.MethodPatch, "/lists/"+url.PathEscape(remote), map[string]string{"name": title}, nil)
}

// find bookmarks the item first if needed.
func (k karakeepLists) find(ctx context.Context, remote string, i item) (string, error) {
	// One seen in a list is surely the item's, as Karakeep may give another with a similar address.
	var known bool
	if err := k.store.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM bookmarks JOIN entries ON key = bookmark_id WHERE item_id = ?)`, i.ID).Scan(&known); err != nil {
		return "", err
	}
	if !known {
		if err := k.addBookmark(ctx, i); err != nil {
			return "", err
		}
	}
	id, err := k.bookmarkOf(ctx, i)
	if err != nil {
		return "", err
	}
	lists, err := k.karakeep.listsHolding(ctx, id)
	if err != nil || !slices.ContainsFunc(lists, func(l karakeepList) bool { return l.ID == remote }) {
		return "", err
	}
	return id, nil
}

func (k karakeepLists) add(ctx context.Context, remote string, i item) (string, error) {
	id, err := k.bookmarkOf(ctx, i)
	if err != nil {
		return "", err
	}
	return id, k.karakeep.call(ctx, http.MethodPut, "/lists/"+url.PathEscape(remote)+"/bookmarks/"+url.PathEscape(id), nil, nil)
}

func (k karakeepLists) bookmarkOf(ctx context.Context, i item) (id string, err error) {
	err = k.store.db.QueryRowContext(ctx, `SELECT bookmark_id FROM bookmarks WHERE item_id = ?`, i.ID).Scan(&id)
	return id, err
}

func (k karakeepLists) remove(ctx context.Context, remote, link string, keys []string) error {
	if len(keys) == 0 {
		id, err := k.karakeep.bookmarkID(ctx, link)
		if err != nil || id == "" {
			return err
		}
		keys = []string{id}
	}
	for _, key := range keys {
		err := k.karakeep.call(ctx, http.MethodDelete, "/lists/"+url.PathEscape(remote)+"/bookmarks/"+url.PathEscape(key), nil, nil)
		var status *statusError
		if errors.As(err, &status) && status.code == http.StatusBadRequest {
			err = nil // It is already out of the list.
		}
		if err := k.karakeep.gone(ctx, err, link); err != nil {
			return err
		}
	}
	return nil
}
