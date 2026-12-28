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

// saveItem keeps whether the reader wants an item saved, for syncKarakeep to carry out.
func (a *app) saveItem(w http.ResponseWriter, r *http.Request) {
	value := r.FormValue("value")
	if value != "0" && value != "1" {
		http.Error(w, "Bad request", http.StatusBadRequest)
		return
	}
	i, err := a.posted(r)
	var kept map[string]bool
	if err == nil {
		kept, err = a.kept(r.Context(), i.URL)
	}
	held, already := kept[i.URL]
	if value == "0" && held {
		http.Error(w, "A Karakeep list holds this, so it stays saved. Take it out of its lists first.", http.StatusConflict)
		return
	}
	if err == nil && value == "0" {
		err = a.store.unbookmark(r.Context(), i.ID)
	} else if err == nil {
		err = a.store.together(r.Context(), func(exec execute) error {
			if err := bookmark(exec, i.ID); err != nil || already {
				return err
			}
			return a.like(exec, i.ID)
		})
	}
	if err != nil {
		fail(w, err)
		return
	}
	a.karakeep.sync()
	if a.youtube != nil {
		a.youtube.sync()
	}
	go a.sendPresses()
	changed(w, r, i.ID)
}

// unbookmark takes the bookmark off an item and any others with its link. One Karakeep holds is to be
// deleted there, even if it wasn't added here. Only a press may do that.
func (s *store) unbookmark(ctx context.Context, id int64) error {
	const marked = `wanted = 1 AND item_id IN (SELECT id FROM items WHERE url = (SELECT url FROM items WHERE id = ?1))`
	return s.each(ctx, id,
		`INSERT OR REPLACE INTO unsent (item_id, kind) SELECT id, 'star' FROM items WHERE source = 'feed' AND (id = ?1 OR id IN (SELECT item_id FROM bookmarks WHERE `+marked+`))`,
		`UPDATE bookmarks SET wanted = 0, created = CASE WHEN created = 0 AND bookmark_id != '' THEN 2 ELSE created END WHERE `+marked,
		`INSERT INTO bookmarks (item_id, wanted, at, bookmark_id, created)
			SELECT ?1, 0, at * 1000, key, 2 FROM `+stillKept+` WHERE url = (SELECT url FROM items WHERE id = ?1) ORDER BY at DESC LIMIT 1
			ON CONFLICT (item_id) DO UPDATE SET bookmark_id = excluded.bookmark_id, created = 2 WHERE wanted = 0 AND created = 0`)
}

// kept has those of the links that are bookmarked here or in Karakeep, and whether a list there
// holds each, which keeps its bookmark. Smart lists only show bookmarks, so they don't count.
func (a *app) kept(ctx context.Context, links ...string) (map[string]bool, error) {
	encoded, err := json.Marshal(links)
	if err != nil {
		return nil, err
	}
	rows, err := a.store.db.QueryContext(ctx, `SELECT url, MAX(holds) FROM (
		SELECT url, editable = 1 OR owned = 0 AS holds FROM `+held+` JOIN lists ON lists.id = list_id WHERE service = 'karakeep'
		UNION ALL SELECT url, 0 FROM `+stillKept+` UNION ALL SELECT url, 0 FROM bookmarks JOIN items ON items.id = item_id WHERE wanted = 1)
		WHERE url IN (SELECT value FROM json_each(?)) GROUP BY url`, string(encoded))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	kept := map[string]bool{}
	for rows.Next() {
		var link string
		var holds bool
		if err := rows.Scan(&link, &holds); err != nil {
			return nil, err
		}
		kept[link] = holds
	}
	return kept, rows.Err()
}

const (
	// leaving are the bookmarks about to be deleted there.
	leaving = `(SELECT bookmark_id FROM bookmarks WHERE wanted = 0 AND created != 0)`
	// stillShown leaves out entries of smart lists that go with their bookmarks.
	stillShown = `NOT (key IN ` + leaving + ` AND list_id IN (SELECT id FROM lists WHERE service = 'karakeep' AND editable = 0 AND owned = 1))`
	stillKept  = `(SELECT * FROM kept WHERE key NOT IN ` + leaving + `)`
	// inKarakeep is every link there, once for each list holding it and once as list 0.
	inKarakeep = `(SELECT list_id, key, url, entries.title, section, at FROM entries JOIN lists ON lists.id = list_id WHERE service = 'karakeep' AND ` + stillShown + `
		UNION ALL SELECT 0, key, url, title, section, at FROM ` + stillKept + `)`
)

// saved is everything bookmarked here or in Karakeep, each address once and the newest
// bookmark first. Entries that aren't items here have no ID.
func (a *app) saved(ctx context.Context) ([]item, error) {
	items, err := a.store.items(ctx, isBookmarked+` OR source != 'youtube' AND url IN
		(SELECT url FROM `+held+` JOIN lists ON lists.id = list_id WHERE service = 'karakeep' UNION ALL SELECT url FROM `+stillKept+`)`)
	if err != nil {
		return nil, err
	}
	rows, err := a.store.db.QueryContext(ctx, `SELECT url, title, section, MAX(at) FROM `+inKarakeep+`
		WHERE (list_id, url) NOT IN (SELECT list_id, url FROM changes WHERE wanted = 0) GROUP BY url`)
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
		due := time.Since(read) >= readEvery["karakeep"]
		// Lists go first, so that a bookmark is kept if one is about to hold it.
		err := a.syncLists(ctx, "karakeep", karakeepLists{a}, &read)
		if due {
			err = errors.Join(err, a.readBookmarks(ctx))
		}
		if err = errors.Join(err, a.syncBookmarks(ctx)); err != nil && ctx.Err() == nil {
			log.Printf("Karakeep: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-a.karakeep.kick:
		case <-time.After(until(read, readEvery["karakeep"])):
		}
	}
}

// readBookmarks takes in what Karakeep holds. An item whose bookmark was deleted there is no
// longer bookmarked here.
func (a *app) readBookmarks(ctx context.Context) error {
	latest, err := a.store.latest(ctx)
	if err != nil {
		return err
	}
	entries, ids, err := a.karakeep.bookmarks(ctx, "/bookmarks")
	if err != nil {
		return err
	}
	encoded, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		var held bool
		if err := a.store.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM kept UNION ALL SELECT 1 FROM bookmarks WHERE bookmark_id != '')`).Scan(&held); err != nil {
			return err
		}
		if held {
			return errors.New("kept the bookmarks here, as Karakeep gave none")
		}
	}
	if err := a.store.together(ctx, func(exec func(string, ...any) (int64, error)) error {
		if _, err := exec(`DELETE FROM kept WHERE key NOT IN (SELECT value FROM json_each(?))`, string(encoded)); err != nil {
			return err
		}
		for _, e := range entries {
			// Karakeep may hold an item's bookmark under a slightly different address.
			if _, err := exec(`INSERT INTO kept (key, url, title, section, at)
				VALUES (?1, IFNULL((SELECT items.url FROM bookmarks JOIN items ON items.id = item_id WHERE bookmark_id = ?1), ?2), ?3, ?4, ?5)
				ON CONFLICT (key) DO UPDATE SET url = excluded.url, title = excluded.title, section = excluded.section, at = excluded.at
				WHERE (url, title, section, at) != (excluded.url, excluded.title, excluded.section, excluded.at)`,
				e.Key, e.URL, e.Title, e.Section, e.At.Unix()); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	missing, err := a.store.items(ctx, `id IN (SELECT item_id FROM bookmarks WHERE wanted = 1 AND bookmark_id != '' AND bookmark_id NOT IN (SELECT value FROM json_each(?)))`, string(encoded))
	if err != nil {
		return err
	}
	for _, i := range missing {
		if err := a.checkGone(ctx, i); err != nil {
			return err
		}
	}
	return a.store.exec(ctx, `DELETE FROM unsent WHERE kind = 'bookmark' AND number <= ?`, latest)
}

// checkGone asks Karakeep itself about a bookmark that wasn't among the others. If it was deleted
// there, the item keeps its place only if the reader bookmarked it again since, here or there.
func (a *app) checkGone(ctx context.Context, i item) error {
	id, err := karakeepLists{a}.bookmarkOf(ctx, i)
	if err != nil || id == "" {
		return err
	}
	if err = a.karakeep.call(ctx, http.MethodGet, "/bookmarks/"+url.PathEscape(id), nil, nil); err == nil || !isStatus(err, http.StatusNotFound) {
		return err
	}
	again, err := a.karakeep.bookmarkID(ctx, i.URL) // Fails if a proxy answered for Karakeep.
	if err != nil {
		return err
	}
	return a.store.together(ctx, func(exec func(string, ...any) (int64, error)) error {
		// Without its ID, syncBookmarks finds or adds the bookmark afresh.
		removed, err := exec(`UPDATE bookmarks SET bookmark_id = '', created = 0,
			wanted = wanted AND (?3 != '' OR EXISTS (SELECT 1 FROM unsent WHERE item_id = ?1 AND kind = 'bookmark')) WHERE item_id = ?1 AND bookmark_id = ?2`, i.ID, id, again)
		if err != nil || removed == 0 {
			return err
		}
		_, err = exec(unsent("star", "source = 'feed' AND id NOT IN (SELECT item_id FROM bookmarks WHERE wanted = 1) AND "+isUnlikeStar), i.ID)
		return err
	})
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
	// Until it has an ID it is still to be sent anyway, and once it has one, deleting it there counts.
	if err := a.store.exec(ctx, `DELETE FROM unsent WHERE item_id = ? AND kind = 'bookmark'`, i.ID); err != nil {
		return err
	}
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
		created = EXISTS (SELECT 1 FROM bookmarks WHERE bookmark_id = ?1 AND created = 1) WHERE item_id = ?2 AND created != 2`, held, i.ID)
}

// removeBookmark deletes an item's bookmark if it was created here or the reader pressed Save off.
func (a *app) removeBookmark(ctx context.Context, i item) error {
	var id string
	var created int
	if err := a.store.db.QueryRowContext(ctx, `SELECT bookmark_id, created FROM bookmarks WHERE item_id = ?`, i.ID).Scan(&id, &created); err != nil {
		return err
	}
	if created != 0 {
		deleted, err := a.deleteBookmark(ctx, i, id, created == 2)
		if isStatus(err, http.StatusNotFound) {
			// It is already gone, unless Karakeep still finds it or a proxy answered for Karakeep.
			again, unread := a.karakeep.bookmarkID(ctx, i.URL)
			if unread != nil {
				return unread
			}
			if again != id {
				deleted, err = true, nil
			}
		}
		if err != nil {
			return err
		}
		if deleted {
			if err := a.store.exec(ctx, `DELETE FROM kept WHERE key = ?`, id); err != nil {
				return err
			}
			if err := a.store.exec(ctx, `DELETE FROM entries WHERE key = ? AND list_id IN (SELECT id FROM lists WHERE service = 'karakeep')`, id); err != nil {
				return err
			}
			// Others with the same link may have been waiting for this too.
			if err := a.store.exec(ctx, `UPDATE bookmarks SET bookmark_id = '', created = 0 WHERE bookmark_id = ? AND wanted = 0`, id); err != nil {
				return err
			}
		}
	}
	return a.store.exec(ctx, `UPDATE bookmarks SET bookmark_id = '', created = 0 WHERE item_id = ? AND wanted = 0`, i.ID)
}

// deleteBookmark deletes a bookmark unless a list holds it, as that would take it out of its lists, or
// the link is wanted again. One that wasn't created here must also have exactly the item's address.
func (a *app) deleteBookmark(ctx context.Context, i item, id string, exact bool) (deleted bool, err error) {
	if exact {
		address, err := a.karakeep.address(ctx, id)
		if err != nil {
			return false, err
		}
		if address != i.URL {
			// It shows at its own address from now on.
			for _, table := range []string{"entries", "kept"} {
				if err := a.store.exec(ctx, `UPDATE `+table+` SET url = ? WHERE key = ?`, address, id); err != nil {
					return false, err
				}
			}
			return false, nil
		}
	}
	lists, err := a.karakeep.listsHolding(ctx, id)
	if err != nil || len(lists) > 0 {
		return false, err
	}
	var needed bool
	if err := a.store.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM changes WHERE url = ?1 AND wanted = 1) OR EXISTS
		(SELECT 1 FROM bookmarks JOIN items ON items.id = item_id WHERE wanted = 1 AND (bookmark_id = ?2 OR url = ?1))`, i.URL, id).Scan(&needed); err != nil || needed {
		return false, err
	}
	err = a.karakeep.call(ctx, http.MethodDelete, "/bookmarks/"+url.PathEscape(id), nil, nil)
	return err == nil, err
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

// address is a bookmark's own address, which may differ slightly from the item's.
func (k *karakeep) address(ctx context.Context, id string) (string, error) {
	var found struct {
		ID      string
		Content struct{ URL string }
	}
	err := k.call(ctx, http.MethodGet, "/bookmarks/"+url.PathEscape(id), nil, &found)
	if err == nil && (found.ID != id || found.Content.URL == "") {
		err = errors.New("no address in the answer for a bookmark")
	}
	return found.Content.URL, err
}

// listsHolding are the manual lists holding a bookmark.
func (k *karakeep) listsHolding(ctx context.Context, id string) ([]karakeepList, error) {
	var found struct{ Lists []karakeepList }
	err := k.call(ctx, http.MethodGet, "/bookmarks/"+url.PathEscape(id)+"/lists", nil, &found)
	if err == nil && found.Lists == nil {
		err = errors.New("no lists in the answer for a bookmark's")
	}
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
	entries, _, err := k.karakeep.bookmarks(ctx, "/lists/"+url.PathEscape(remote)+"/bookmarks")
	return entries, err
}

// bookmarks reads every page of them, giving the links and every ID.
func (k *karakeep) bookmarks(ctx context.Context, from string) (entries []entry, ids []string, err error) {
	for cursor := ""; ; {
		var page struct {
			Bookmarks []struct {
				ID, Title string
				CreatedAt time.Time
				Content   struct{ Title, Type, URL string }
			}
			NextCursor string
		}
		path := from + "?limit=100"
		if cursor != "" {
			path += "&cursor=" + url.QueryEscape(cursor)
		}
		if err := k.call(ctx, http.MethodGet, path, nil, &page); err != nil {
			return nil, nil, err
		}
		for _, b := range page.Bookmarks {
			ids = append(ids, b.ID)
			if b.Content.Type == "link" {
				entries = append(entries, entry{
					Key: b.ID, URL: b.Content.URL, Title: cmp.Or(b.Title, b.Content.Title, b.Content.URL), Section: domain(b.Content.URL), At: b.CreatedAt,
				})
			}
		}
		if cursor = page.NextCursor; cursor == "" {
			return entries, ids, nil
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

// delete leaves the list's bookmarks in Karakeep, and puts the lists nested in it at the top.
func (k karakeepLists) delete(ctx context.Context, remote string) error {
	err := k.karakeep.call(ctx, http.MethodDelete, "/lists/"+url.PathEscape(remote), nil, nil)
	if !isStatus(err, http.StatusNotFound) {
		return err
	}
	// It is already gone, unless a proxy answered for Karakeep.
	lists, unread := k.lists(ctx)
	if unread != nil {
		return unread
	}
	if slices.ContainsFunc(lists, func(l list) bool { return l.Remote == remote }) {
		return err
	}
	return nil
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
