package main

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	listsEvery   = 30 * time.Minute
	maxListTitle = 100 // Karakeep's limit; YouTube's is longer.
)

// held are the entries of every list as the reader last left them, whether or not they are sent yet.
const held = `(SELECT list_id, url FROM entries WHERE (list_id, url) NOT IN (SELECT list_id, url FROM changes)
	UNION SELECT list_id, url FROM changes WHERE wanted = 1)`

const isListed = `url IN (SELECT url FROM ` + held + ` JOIN lists ON lists.id = list_id WHERE editable = 1)`

// within pairs every list with itself and each list nested in it, at any depth.
const within = `(WITH RECURSIVE within (top, id) AS (SELECT id, id FROM lists UNION
	SELECT top, child.id FROM within JOIN lists holder ON holder.id = within.id
	JOIN nested ON parent = holder.remote_id AND parent != '' JOIN lists child ON child.id = list_id AND child.service = holder.service)
	SELECT top, id FROM within)`

// list is one of the reader's YouTube playlists or Karakeep lists.
type list struct {
	ID       int64
	Service  string // karakeep or youtube
	Remote   string // Its ID there, or "" until it is made there.
	Parent   string // The remote ID of the list it is nested in, only when just read from there.
	Parents  string // The titles of the lists it is nested in.
	Title    string
	Renamed  bool // Whether the title is still to be sent.
	Editable bool // Whether entries can be added and removed.
	Owned    bool // Whether it can be renamed.
	Size     int  // How many entries the service said it had when last read, or -1 if it doesn't say.
	ReadAt   int64
	Count    int     // How many addresses it and the lists nested in it hold.
	Above    []int64 // It and every list it is nested in.
	Nests    bool    // Whether others are nested in it.
	Label    string  // The shortest name telling it apart from the others.
}

// Name is the list's title after those of the lists it is nested in.
func (l list) Name() string { return l.Parents + l.Title }

// entry is a story or video in a list.
type entry struct {
	Key     string // Its ID in the list.
	URL     string
	Title   string
	Section string // Its channel or site.
	At      time.Time
}

// change is an entry the reader added or removed, until the service has it.
type change struct {
	List   list
	URL    string
	Item   int64 // The item added.
	Wanted bool
	Sent   bool // Whether adding it was tried, so that it may be there.
}

// shelf is a service holding lists.
type shelf interface {
	lists(ctx context.Context) ([]list, error)
	entries(ctx context.Context, remote string) ([]entry, error)
	create(ctx context.Context, title string) (remote string, err error)
	rename(ctx context.Context, remote, title string) error
	// find gives the item's key in a list, or "" when it isn't there.
	find(ctx context.Context, remote string, i item) (key string, err error)
	add(ctx context.Context, remote string, i item) (key string, err error)
	// remove takes an address out of a list. The keys known for it may be out of date or missing.
	remove(ctx context.Context, remote, url string, keys []string) error
}

// errRefused is a service never accepting an entry, such as a deleted video.
var errRefused = errors.New("refused")

func (s *store) lists(ctx context.Context, where string, args ...any) ([]list, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, service, remote_id, parents, title, renamed, editable, owned, size, read_at, IFNULL(entries, 0),
		(SELECT json_group_array(w.top) FROM `+within+` w WHERE w.id = lists.id), EXISTS (SELECT 1 FROM `+within+` w WHERE w.top = lists.id AND w.id != lists.id)
		FROM lists LEFT JOIN (SELECT w.top, COUNT(DISTINCT url) AS entries FROM `+held+` JOIN `+within+` w ON w.id = list_id GROUP BY w.top) ON top = id
		WHERE `+where+` ORDER BY parents || title COLLATE NOCASE, id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var lists []list
	for rows.Next() {
		var l list
		var above string
		if err := rows.Scan(&l.ID, &l.Service, &l.Remote, &l.Parents, &l.Title, &l.Renamed, &l.Editable, &l.Owned, &l.Size, &l.ReadAt, &l.Count, &above, &l.Nests); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(above), &l.Above); err != nil {
			return nil, err
		}
		lists = append(lists, l)
	}
	return lists, rows.Err()
}

// lists are those of the services connected now, by label with the empty ones last.
func (a *app) lists(ctx context.Context) ([]list, error) {
	lists, err := a.store.lists(ctx, `service = 'karakeep' AND ? OR service = 'youtube' AND ?`, a.karakeep != nil, a.youtube != nil && a.youtube.connected(ctx))
	label(lists)
	slices.SortStableFunc(lists, func(x, y list) int {
		if (x.Count == 0) != (y.Count == 0) {
			return cmp.Compare(y.Count, x.Count)
		}
		return cmp.Compare(strings.ToLower(x.Label), strings.ToLower(y.Label))
	})
	return lists, err
}

// label names each list by its title, with its parent's when others share that, or its full path
// when they share both.
func label(lists []list) {
	near := func(l list) string {
		parents := strings.SplitAfter(l.Parents, " / ")
		return strings.Join(parents[max(0, len(parents)-2):], "") + l.Title
	}
	titles, nears := map[string]int{}, map[string]int{}
	for _, l := range lists {
		titles[l.Title]++
		nears[near(l)]++
	}
	for n, l := range lists {
		switch {
		case titles[l.Title] == 1:
			lists[n].Label = l.Title
		case nears[near(l)] == 1:
			lists[n].Label = near(l)
		default:
			lists[n].Label = l.Name()
		}
	}
}

// list is a connected service's list, or an error when there is none with the ID.
func (a *app) list(ctx context.Context, id string) (list, error) {
	lists, err := a.lists(ctx)
	if err != nil {
		return list{}, err
	}
	for _, l := range lists {
		if itoa(l.ID) == id {
			return l, nil
		}
	}
	return list{}, sql.ErrNoRows
}

// Shelf is the service whose lists can hold the item.
func (i item) Shelf() string {
	if i.Source == "youtube" {
		return "youtube"
	}
	return "karakeep"
}

// choice is a list in an item's menu.
type choice struct {
	list
	In bool
}

// file gives cards the lists their menus show: those they can go in, and others that hold them. An
// entry keeps the list it can be removed from only if one there that can be changed holds it.
func (a *app) file(ctx context.Context, groups []group) error {
	lists, err := a.lists(ctx)
	if err != nil || len(lists) == 0 {
		return err
	}
	var urls []string
	for _, g := range groups {
		for _, c := range g.Cards {
			urls = append(urls, c.URL)
		}
	}
	encoded, err := json.Marshal(urls)
	if err != nil {
		return err
	}
	rows, err := a.store.db.QueryContext(ctx, `SELECT list_id, url FROM `+held+` WHERE url IN (SELECT value FROM json_each(?))`, string(encoded))
	if err != nil {
		return err
	}
	defer rows.Close()
	type place struct {
		list int64
		url  string
	}
	in := map[place]bool{}
	for rows.Next() {
		var p place
		if err := rows.Scan(&p.list, &p.url); err != nil {
			return err
		}
		in[p] = true
	}
	for _, g := range groups {
		for n := range g.Cards {
			c := &g.Cards[n]
			removable := false
			for _, l := range lists {
				if in := in[place{l.ID, c.URL}]; l.Service == c.Shelf() && (l.Editable || in) {
					c.Lists = append(c.Lists, choice{l, in})
					c.Listed = c.Listed || in
					removable = removable || in && l.Editable && slices.Contains(l.Above, c.List)
				}
			}
			if !removable {
				c.List = 0
			}
		}
	}
	return rows.Err()
}

// contents are the entries of a list and those nested in it, each address once, after those just
// added. One list's are in its order, and several's by when they were added. Ones that aren't items
// here have no ID.
func (a *app) contents(ctx context.Context, l list) ([]item, error) {
	items, err := a.store.items(ctx, `url IN (SELECT url FROM `+held+` WHERE list_id IN (SELECT id FROM `+within+` WHERE top = ?)) AND (source = 'youtube') = ?`, l.ID, l.Service == "youtube")
	if err != nil {
		return nil, err
	}
	known := map[string]item{}
	for _, i := range items {
		known[i.URL] = i
	}
	rows, err := a.store.db.QueryContext(ctx, `SELECT h.url, IFNULL(title, ''), IFNULL(section, ''), IFNULL(at, 0), MIN(IFNULL(position, -1))
		FROM `+held+` h LEFT JOIN entries e ON e.list_id = h.list_id AND e.url = h.url
		WHERE h.list_id IN (SELECT id FROM `+within+` WHERE top = ?) GROUP BY h.url ORDER BY MIN(IFNULL(position, -1)) >= 0, CASE WHEN ? THEN 0 ELSE MIN(IFNULL(position, -1)) END, at DESC`, l.ID, l.Nests)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var contents []item
	for rows.Next() {
		i := item{Source: "feed"}
		if l.Service == "youtube" {
			i.Source = "youtube"
		}
		var at, position int64
		if err := rows.Scan(&i.URL, &i.Title, &i.Section, &at, &position); err != nil {
			return nil, err
		}
		i.At = time.Unix(at, 0)
		if found, ok := known[i.URL]; ok {
			i = found
		}
		contents = append(contents, i)
	}
	return contents, rows.Err()
}

// want keeps what the reader wants of an entry, for syncLists to carry out.
func (a *app) want(ctx context.Context, l list, url string, item int64, wanted bool) error {
	if !l.Editable {
		return sql.ErrNoRows
	}
	var err error
	if wanted {
		err = a.store.exec(ctx, `INSERT INTO changes (list_id, url, item_id, wanted) VALUES (?, ?, ?, 1)
			ON CONFLICT (list_id, url) DO UPDATE SET item_id = excluded.item_id, wanted = 1`, l.ID, url, item)
	} else {
		// Undoing an addition before it is sent only forgets it, as the reader may have put the
		// entry there elsewhere without it showing here yet.
		err = a.store.exec(ctx, `DELETE FROM changes WHERE list_id = ?1 AND url = ?2 AND sent = 0
			AND NOT EXISTS (SELECT 1 FROM entries WHERE list_id = ?1 AND url = ?2)`, l.ID, url)
		if err == nil {
			err = a.store.exec(ctx, `UPDATE changes SET wanted = 0 WHERE list_id = ? AND url = ?`, l.ID, url)
		}
		if err == nil {
			err = a.store.exec(ctx, `INSERT OR IGNORE INTO changes (list_id, url, item_id, wanted)
				SELECT DISTINCT list_id, url, 0, 0 FROM entries WHERE list_id = ? AND url = ?`, l.ID, url)
		}
	}
	a.syncSoon(l.Service)
	return err
}

func (a *app) syncSoon(service string) {
	if service == "youtube" {
		a.youtube.sync()
	} else {
		a.karakeep.sync()
	}
}

// fileItem adds an item to a list or removes it, from the item's menu.
func (a *app) fileItem(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	add := r.FormValue("add")
	i, err := a.store.item(r.Context(), id)
	var l list
	if err == nil {
		l, err = a.list(r.Context(), cmp.Or(add, r.FormValue("remove")))
	}
	if err == nil && l.Service != i.Shelf() {
		err = sql.ErrNoRows
	}
	if err == nil && l.Service == "karakeep" && add != "" {
		err = a.store.bookmark(r.Context(), id)
	}
	if err == nil {
		err = a.want(r.Context(), l, i.URL, id, add != "")
	}
	if err != nil {
		fail(w, err)
		return
	}
	changed(w, r, id)
}

// remove takes an address out of a list and those nested in it, where they can be changed.
func (a *app) remove(ctx context.Context, from list, url string) error {
	lists, err := a.lists(ctx)
	if err != nil {
		return err
	}
	err = sql.ErrNoRows
	for _, l := range lists {
		if l.Editable && slices.Contains(l.Above, from.ID) {
			if err = a.want(ctx, l, url, 0, false); err != nil {
				return err
			}
		}
	}
	return err
}

// editList renames a list, or removes an entry that isn't an item here from it and any nested in it.
func (a *app) editList(w http.ResponseWriter, r *http.Request) {
	l, err := a.list(r.Context(), r.PathValue("id"))
	if url := r.FormValue("remove"); err == nil && url != "" {
		err = a.remove(r.Context(), l, url)
	} else if err == nil {
		title, ok := listTitle(w, r)
		if !ok {
			return
		}
		err = a.store.exec(r.Context(), `UPDATE lists SET title = ?1, renamed = 1 WHERE id = ?2 AND owned = 1 AND title != ?1`, title, l.ID)
		a.syncSoon(l.Service)
	}
	if err != nil {
		fail(w, err)
		return
	}
	back := "/?list=" + itoa(l.ID)
	if sort := cameFrom(r).Query().Get("sort"); sort != "" {
		back += "&" + url.Values{"sort": {sort}}.Encode()
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}

func (a *app) createList(w http.ResponseWriter, r *http.Request) {
	service := r.FormValue("service")
	if !(service == "karakeep" && a.karakeep != nil || service == "youtube" && a.youtube != nil && a.youtube.connected(r.Context())) {
		http.Error(w, "Bad request", http.StatusBadRequest)
		return
	}
	title, ok := listTitle(w, r)
	if !ok {
		return
	}
	// Pressing twice makes one list.
	var id int64
	err := a.store.db.QueryRowContext(r.Context(), `INSERT INTO lists (service, title) VALUES (?, ?)
		ON CONFLICT (service, title) WHERE remote_id = '' DO UPDATE SET title = title RETURNING id`, service, title).Scan(&id)
	if err != nil {
		fail(w, err)
		return
	}
	a.syncSoon(service)
	http.Redirect(w, r, "/?list="+itoa(id), http.StatusSeeOther)
}

// listTitle is the title posted, if both services accept it.
func listTitle(w http.ResponseWriter, r *http.Request) (string, bool) {
	title := strings.TrimSpace(r.FormValue("title"))
	if title == "" || utf8.RuneCountInString(title) > maxListTitle || strings.ContainsAny(title, "<>") {
		http.Error(w, "Choose a title of up to 100 characters, without < or >.", http.StatusBadRequest)
		return "", false
	}
	return title, true
}

// syncLists makes new lists, reads every list when that is due, and sends the reader's changes.
func (a *app) syncLists(ctx context.Context, service string, s shelf, read *time.Time) error {
	created, err := a.store.lists(ctx, "service = ? AND remote_id = ''", service)
	if err == nil && (len(created) > 0 || time.Since(*read) >= listsEvery) {
		if err = a.readLists(ctx, service, s); err == nil {
			*read = time.Now()
		}
	}
	return errors.Join(err, a.sendChanges(ctx, service, s))
}

func (a *app) readLists(ctx context.Context, service string, s shelf) error {
	remote, err := s.lists(ctx)
	if err != nil {
		return err
	}
	local, err := a.store.lists(ctx, "service = ?", service)
	if err != nil {
		return err
	}
	for _, r := range remote {
		n := slices.IndexFunc(local, func(l list) bool { return l.Remote == r.Remote })
		if n < 0 { // Made there, perhaps from here by a request whose answer was lost.
			n = slices.IndexFunc(local, func(l list) bool { return l.Remote == "" && l.Title == r.Title })
		}
		if n < 0 {
			err = a.store.exec(ctx, `INSERT INTO lists (service, remote_id, parents, title, editable, owned) VALUES (?, ?, ?, ?, ?, ?)`,
				service, r.Remote, r.Parents, r.Title, r.Editable, r.Owned)
		} else {
			local[n].Remote = r.Remote
			err = a.store.exec(ctx, `UPDATE lists SET remote_id = ?, parents = ?, title = CASE WHEN renamed THEN title ELSE ? END, editable = ?, owned = ? WHERE id = ?`,
				r.Remote, r.Parents, r.Title, r.Editable, r.Owned, local[n].ID)
		}
		if err == nil {
			err = a.store.exec(ctx, `INSERT OR REPLACE INTO nested SELECT id, ? FROM lists WHERE service = ? AND remote_id = ?`, r.Parent, service, r.Remote)
		}
		if err != nil {
			return err
		}
	}
	for _, l := range local {
		if l.Remote == "" {
			made, err := s.create(ctx, l.Title)
			if err != nil {
				return err
			}
			if err := a.store.exec(ctx, `UPDATE lists SET remote_id = ?, renamed = title != ?, read_at = ? WHERE id = ?`, made, l.Title, time.Now().Unix(), l.ID); err != nil {
				return err
			}
		} else if !slices.ContainsFunc(remote, func(r list) bool { return r.Remote == l.Remote }) && time.Since(time.Unix(l.ReadAt, 0)) > 10*time.Minute {
			// Deleted there. One made moments ago may not be listed yet.
			if err := a.store.exec(ctx, `DELETE FROM lists WHERE id = ?`, l.ID); err != nil {
				return err
			}
		}
	}
	if err := a.store.exec(ctx, `DELETE FROM entries WHERE list_id NOT IN (SELECT id FROM lists)`); err != nil {
		return err
	}
	if err := a.store.exec(ctx, `DELETE FROM nested WHERE list_id NOT IN (SELECT id FROM lists)`); err != nil {
		return err
	}
	if err := a.store.exec(ctx, `DELETE FROM changes WHERE list_id NOT IN (SELECT id FROM lists WHERE editable = 1)`); err != nil {
		return err
	}

	if local, err = a.store.lists(ctx, "service = ?", service); err != nil {
		return err
	}
	var failed error
	for _, l := range local {
		n := slices.IndexFunc(remote, func(r list) bool { return r.Remote == l.Remote })
		// The size misses one entry replacing another, so read each list daily too.
		if n < 0 || remote[n].Size == l.Size && l.Size >= 0 && time.Since(time.Unix(l.ReadAt, 0)) < 24*time.Hour {
			continue
		}
		entries, err := s.entries(ctx, l.Remote)
		if err == nil {
			err = a.store.fill(ctx, l.ID, remote[n].Size, entries)
		}
		failed = cmp.Or(failed, err)
	}
	return failed
}

// fill replaces a list's entries with those just read.
func (s *store) fill(ctx context.Context, id int64, size int, entries []entry) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM entries WHERE list_id = ?`, id); err != nil {
		return err
	}
	for n, e := range entries {
		// Karakeep may hold an item's bookmark under a slightly different address.
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO entries (list_id, key, url, title, section, at, position)
			VALUES (?1, ?2, IFNULL((SELECT items.url FROM bookmarks JOIN items ON items.id = item_id WHERE bookmark_id = ?2), ?3), ?4, ?5, ?6, ?7)`,
			id, e.Key, e.URL, e.Title, e.Section, e.At.Unix(), n); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE lists SET size = ?, read_at = ? WHERE id = ?`, size, time.Now().Unix(), id); err != nil {
		return err
	}
	return tx.Commit()
}

func (a *app) sendChanges(ctx context.Context, service string, s shelf) error {
	renamed, err := a.store.lists(ctx, "service = ? AND remote_id != '' AND renamed = 1", service)
	if err != nil {
		return err
	}
	var failed error
	for _, l := range renamed {
		err := s.rename(ctx, l.Remote, l.Title)
		if err == nil {
			err = a.store.exec(ctx, `UPDATE lists SET renamed = 0 WHERE id = ? AND title = ?`, l.ID, l.Title)
		}
		failed = cmp.Or(failed, err)
	}
	changes, err := a.store.changes(ctx, service)
	if err != nil {
		return err
	}
	for _, c := range changes {
		if c.Wanted {
			err = a.sendAdded(ctx, s, c)
		} else {
			err = a.sendRemoved(ctx, s, c)
		}
		var status *statusError
		if err != nil && !errors.As(err, &status) {
			return err // The service is down.
		}
		failed = cmp.Or(failed, err)
	}
	return failed
}

func (s *store) changes(ctx context.Context, service string) ([]change, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT list_id, remote_id, url, item_id, wanted, sent FROM changes JOIN lists ON id = list_id
		WHERE service = ? AND remote_id != '' ORDER BY changes.rowid`, service)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var changes []change
	for rows.Next() {
		var c change
		if err := rows.Scan(&c.List.ID, &c.List.Remote, &c.URL, &c.Item, &c.Wanted, &c.Sent); err != nil {
			return nil, err
		}
		changes = append(changes, c)
	}
	return changes, rows.Err()
}

// done forgets a change that was carried out, unless the reader has changed their mind since.
func (s *store) done(ctx context.Context, c change) error {
	return s.exec(ctx, `DELETE FROM changes WHERE list_id = ? AND url = ? AND wanted = ?`, c.List.ID, c.URL, c.Wanted)
}

func (a *app) sendAdded(ctx context.Context, s shelf, c change) error {
	i, err := a.store.item(ctx, c.Item)
	if err != nil {
		return err
	}
	key, err := s.find(ctx, c.List.Remote, i)
	if err != nil {
		return err
	}
	found := key != ""
	if !found {
		marked, err := a.store.db.ExecContext(ctx, `UPDATE changes SET sent = 1 WHERE list_id = ? AND url = ? AND wanted = 1`, c.List.ID, c.URL)
		if err != nil {
			return err
		}
		if n, err := marked.RowsAffected(); err != nil || n == 0 {
			return err // The reader has undone it.
		}
		if key, err = s.add(ctx, c.List.Remote, i); errors.Is(err, errRefused) {
			log.Printf("List: %v", err)
			return a.store.done(ctx, c)
		} else if err != nil {
			return err
		}
	}
	if err := a.store.exec(ctx, `INSERT OR REPLACE INTO entries (list_id, key, url, title, section, at, position) VALUES (?, ?, ?, ?, ?, ?, -1)`,
		c.List.ID, key, c.URL, i.Title, i.Section, i.At.Unix()); err != nil {
		return err
	}
	if found && !c.Sent {
		// The reader put it there elsewhere, so undoing the press here must not remove it.
		return a.store.exec(ctx, `DELETE FROM changes WHERE list_id = ? AND url = ?`, c.List.ID, c.URL)
	}
	return a.store.done(ctx, c)
}

func (a *app) sendRemoved(ctx context.Context, s shelf, c change) error {
	var joined string
	if err := a.store.db.QueryRowContext(ctx, `SELECT IFNULL(GROUP_CONCAT(key, ' '), '') FROM entries WHERE list_id = ? AND url = ?`, c.List.ID, c.URL).Scan(&joined); err != nil {
		return err
	}
	// Without either, it has gone from the list since.
	if keys := strings.Fields(joined); len(keys) > 0 || c.Sent {
		if err := s.remove(ctx, c.List.Remote, c.URL, keys); err != nil {
			return err
		}
	}
	if err := a.store.exec(ctx, `DELETE FROM entries WHERE list_id = ? AND url = ?`, c.List.ID, c.URL); err != nil {
		return err
	}
	// Adding it again from here starts afresh.
	if err := a.store.exec(ctx, `UPDATE changes SET sent = 0 WHERE list_id = ? AND url = ?`, c.List.ID, c.URL); err != nil {
		return err
	}
	return a.store.done(ctx, c)
}
