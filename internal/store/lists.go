package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/url"
	"strings"
	"time"
)

// The list shown, for cards on pages that aren't a list's. Lists from the services start at 1.
const (
	NoList   = int64(-1)
	QueueOwn = int64(0) // The Today playlist behind Queue, which isn't among the lists.
)

// newList is an ID no list has had, so that a page left open can't change another list.
const newList = `(SELECT MAX(id) + 1 FROM (SELECT id FROM lists UNION ALL SELECT list_id FROM deleted))`

// held are the entries of every list as the reader last left them, whether or not they are sent yet.
const held = `(SELECT list_id, url FROM entries WHERE (list_id, url) NOT IN (SELECT list_id, url FROM changes UNION ALL SELECT list_id, url FROM moves) AND ` + stillShown + `
	UNION SELECT list_id, url FROM changes WHERE wanted = 1 AND (list_id, url) NOT IN (SELECT list_id, url FROM moves))`

// isMedia are the items whose service has lists of its own, so that Karakeep's lists don't hold them.
const isMedia = `source IN ('podcast', 'youtube')`

const isListed = `url IN (SELECT url FROM ` + held + ` JOIN lists ON lists.id = list_id WHERE editable = 1)`

// within pairs every list with itself and each list nested in it, at any depth.
const within = `(WITH RECURSIVE within (top, id) AS (SELECT id, id FROM lists UNION
	SELECT top, child.id FROM within JOIN lists holder ON holder.id = within.id
	JOIN nested ON parent = holder.remote_id AND parent != '' JOIN lists child ON child.id = list_id AND child.service = holder.service)
	SELECT top, id FROM within)`

// List is one of the reader's YouTube or Pocket Casts playlists or Karakeep lists.
type List struct {
	ID       int64
	Service  string // karakeep, podcast or youtube
	Remote   string // Its ID there, or "" until it is made there.
	Parent   string // The remote ID of the list it is nested in, only when just read from there.
	Parents  string // The titles of the lists it is nested in.
	Title    string
	Renamed  bool // Whether the title is still to be sent.
	Editable bool // Whether entries can be added and removed.
	Owned    bool // Whether it can be renamed and deleted.
	Size     int  // How many entries the service said it had when last read, or -1 if it doesn't say.
	ReadAt   int64
	Count    int     // How many addresses it and the lists nested in it hold.
	Above    []int64 // It and every list it is nested in.
	Nests    bool    // Whether others are nested in it.
}

// Name is the list's title after those of the lists it is nested in.
func (l List) Name() string { return l.Parents + l.Title }

// Address is the list's page: YouTube's own address for a playlist, once it is there.
func (l List) Address() string {
	if l.Service == "youtube" && l.Remote != "" {
		return "/playlist?" + url.Values{"list": {l.Remote}}.Encode()
	}
	return "/lists/" + itoa(l.ID)
}

// Entry is a story or video in a list.
type Entry struct {
	Key     string // Its ID in the list.
	URL     string
	Title   string
	Section string // Its channel or site.
	Channel string // The ID of a video's channel, or "".
	At      time.Time
}

// Change is an entry the reader added or removed, until the service has it.
type Change struct {
	List   List
	URL    string
	Item   int64 // The item added.
	Wanted bool
	Sent   bool // Whether adding it was tried, so that it may be there.
}

// Lists are the services' lists, by name.
func (s *Store) Lists(ctx context.Context, services ...string) ([]List, error) {
	encoded, err := array(services)
	if err != nil {
		return nil, err
	}
	return s.lists(ctx, `service IN (SELECT value FROM json_each(?))`, encoded)
}

// Unmade are a service's lists that are still to be made there.
func (s *Store) Unmade(ctx context.Context, service string) ([]List, error) {
	return s.lists(ctx, `service = ? AND remote_id = ''`, service)
}

// Renamed are a service's lists whose titles are still to be sent.
func (s *Store) Renamed(ctx context.Context, service string) ([]List, error) {
	return s.lists(ctx, `service = ? AND remote_id != '' AND renamed = 1`, service)
}

func (s *Store) lists(ctx context.Context, where string, args ...any) ([]List, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, service, remote_id, parents, title, renamed, editable, owned, size, read_at, IFNULL(entries, 0),
		(SELECT json_group_array(w.top) FROM `+within+` w WHERE w.id = lists.id), EXISTS (SELECT 1 FROM `+within+` w WHERE w.top = lists.id AND w.id != lists.id)
		FROM lists LEFT JOIN (SELECT w.top, COUNT(DISTINCT url) AS entries FROM `+held+` JOIN `+within+` w ON w.id = list_id GROUP BY w.top) ON top = id
		WHERE `+where+` ORDER BY parents || title COLLATE NOCASE, id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var lists []List
	for rows.Next() {
		var l List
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

// Forget drops a deleted list with all that was still to be sent for it. Entries on their way to it
// stay where they were, and the lists nested in it move to the top, as they do in Karakeep.
func (s *Store) Forget(ctx context.Context, l List) (bool, error) {
	forgotten := false
	err := s.together(ctx, func(exec execute) error {
		noted, err := exec(`INSERT INTO deleted (list_id, service, remote_id) SELECT id, service, remote_id FROM lists WHERE id = ? AND remote_id = ?`, l.ID, l.Remote)
		if err != nil || noted == 0 {
			return err
		}
		forgotten = true
		path := l.Name() + " / "
		if _, err := exec(`UPDATE lists SET parents = substr(parents, length(?1) + 1) WHERE id IN (SELECT id FROM `+within+` WHERE top = ?2) AND substr(parents, 1, length(?1)) = ?1`, path, l.ID); err != nil {
			return err
		}
		for _, statement := range []string{
			`UPDATE nested SET parent = '' WHERE parent != '' AND parent = (SELECT remote_id FROM lists WHERE id = ?1)`,
			`DELETE FROM changes WHERE list_id = ?1`,
			`DELETE FROM entries WHERE list_id = ?1`,
			`DELETE FROM filed WHERE list_id = ?1`,
			`DELETE FROM moves WHERE ?1 IN (list_id, to_id)`,
			`DELETE FROM nested WHERE list_id = ?1`,
			`DELETE FROM refusals WHERE list_id = ?1`,
			`DELETE FROM lists WHERE id = ?1`,
		} {
			if _, err := exec(statement, l.ID); err != nil {
				return err
			}
		}
		return nil
	})
	return forgotten, err
}

// ReadingLists keeps what Karakeep's lists hold before they are read again. What moved from one to another there would
// otherwise be in neither until both are read, which can take a while when one fails.
func (s *Store) ReadingLists(ctx context.Context) error {
	return s.exec(ctx, `INSERT OR IGNORE INTO filed SELECT list_id, url FROM `+held+` JOIN lists ON lists.id = list_id WHERE service = 'karakeep' AND editable = 1`)
}

// ListsRead forgets that, as every list was read.
func (s *Store) ListsRead(ctx context.Context) error { return s.exec(ctx, `DELETE FROM filed`) }

// Fill replaces a list's entries with those just read, and likes the items in a Karakeep list or a YouTube
// playlist.
func (s *Store) Fill(ctx context.Context, id int64, size int, entries []Entry) error {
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
	read, err := tx.ExecContext(ctx, `UPDATE lists SET size = ?, read_at = ? WHERE id = ?`, size, time.Now().Unix(), id)
	if err != nil {
		return err
	}
	if n, err := read.RowsAffected(); err != nil || n == 0 {
		return err // The list was deleted while it was read.
	}
	for service, like := range map[string]string{"karakeep": likeSaved, "youtube": likePlaylisted} {
		if _, err := tx.ExecContext(ctx, like+` AND EXISTS (SELECT 1 FROM lists WHERE id = ? AND service = ?)`, id, service); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Changes are those still to be sent to a service, the oldest first.
func (s *Store) Changes(ctx context.Context, service string) ([]Change, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT list_id, remote_id, url, item_id, wanted, sent FROM changes JOIN lists ON id = list_id
		WHERE service = ? AND remote_id != '' ORDER BY changes.rowid`, service)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var changes []Change
	for rows.Next() {
		var c Change
		if err := rows.Scan(&c.List.ID, &c.List.Remote, &c.URL, &c.Item, &c.Wanted, &c.Sent); err != nil {
			return nil, err
		}
		changes = append(changes, c)
	}
	return changes, rows.Err()
}

// Done forgets a change that was carried out, unless the reader has changed their mind since.
func (s *Store) Done(ctx context.Context, c Change) error {
	return s.exec(ctx, `DELETE FROM changes WHERE list_id = ? AND url = ? AND wanted = ?`, c.List.ID, c.URL, c.Wanted)
}

// Want keeps what the reader wants of an entry, for the list's service to be sent. Adding a video to a playlist
// likes it too, and removing it leaves the like.
func (s *Store) Want(ctx context.Context, l List, url string, item int64, wanted bool) error {
	return s.together(ctx, func(exec execute) error {
		if err := want(exec, l, url, item, wanted); err != nil || !wanted || l.Service != "youtube" {
			return err
		}
		return like(exec, item)
	})
}

func want(exec execute, l List, url string, item int64, wanted bool) error {
	if !l.Editable {
		return sql.ErrNoRows
	}
	var err error
	if wanted {
		_, err = exec(`INSERT INTO changes (list_id, url, item_id, wanted) VALUES (?, ?, ?, 1)
			ON CONFLICT (list_id, url) DO UPDATE SET item_id = excluded.item_id, wanted = 1`, l.ID, url, item)
	} else {
		// Undoing an addition before it is sent only forgets it, as the reader may have put the
		// entry there elsewhere without it showing here yet.
		_, err = exec(`DELETE FROM changes WHERE list_id = ?1 AND url = ?2 AND sent = 0
			AND NOT EXISTS (SELECT 1 FROM entries WHERE list_id = ?1 AND url = ?2)`, l.ID, url)
		if err == nil {
			_, err = exec(`UPDATE changes SET wanted = 0 WHERE list_id = ? AND url = ?`, l.ID, url)
		}
		if err == nil {
			_, err = exec(`INSERT OR IGNORE INTO changes (list_id, url, item_id, wanted)
				SELECT DISTINCT list_id, url, 0, 0 FROM entries WHERE list_id = ? AND url = ?`, l.ID, url)
		}
		if err == nil {
			_, err = exec(`DELETE FROM filed WHERE list_id = ? AND url = ?`, l.ID, url)
		}
	}
	if err == nil {
		_, err = exec(`DELETE FROM moves WHERE list_id = ? AND url = ?`, l.ID, url)
	}
	if err == nil {
		_, err = exec(`DELETE FROM refusals WHERE list_id = ? AND url = ?`, l.ID, url)
	}
	return err
}

// StartingAs is an entry of a service's list that isn't an item here. What is in Karakeep or a YouTube playlist
// starts liked.
func StartingAs(service string) Item {
	switch service {
	case "karakeep":
		return Item{Source: "feed", Rating: 1}
	case "youtube":
		return Item{Source: service, Rating: 1}
	}
	return Item{Source: service}
}

// Contents are the entries of a list and those nested in it, each address once, after those just
// added. One list's are in its order, and several's by when they were added. Ones that aren't items
// here have no ID.
func (s *Store) Contents(ctx context.Context, l List) ([]Item, error) {
	items, err := s.items(ctx, `url IN (SELECT url FROM `+held+` WHERE list_id IN (SELECT id FROM `+within+` WHERE top = ?)) AND CASE WHEN `+isMedia+` THEN source ELSE 'karakeep' END = ?`, l.ID, l.Service)
	if err != nil {
		return nil, err
	}
	known := map[string]Item{}
	for _, i := range items {
		known[i.URL] = i
	}
	rows, err := s.db.QueryContext(ctx, `SELECT h.url, IFNULL(title, ''), IFNULL(section, ''), IFNULL(at, 0), MIN(IFNULL(position, -1)),
		IFNULL((SELECT length FROM video_lengths WHERE video_lengths.url = h.url), 0)
		FROM `+held+` h LEFT JOIN entries e ON e.list_id = h.list_id AND e.url = h.url
		WHERE h.list_id IN (SELECT id FROM `+within+` WHERE top = ?) GROUP BY h.url ORDER BY MIN(IFNULL(position, -1)) >= 0, CASE WHEN ? THEN 0 ELSE MIN(IFNULL(position, -1)) END, at DESC`, l.ID, l.Nests)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var contents []Item
	for rows.Next() {
		i := StartingAs(l.Service)
		var at, position int64
		if err := rows.Scan(&i.URL, &i.Title, &i.Section, &at, &position, &i.Length); err != nil {
			return nil, err
		}
		if l.Service != "youtube" {
			i.Length = 0
		}
		i.At = time.Unix(at, 0)
		if found, ok := known[i.URL]; ok {
			i = found
		}
		contents = append(contents, i)
	}
	return contents, rows.Err()
}

// CreateList adds a list to be made in a service, and gives its ID. Asking twice makes one list.
func (s *Store) CreateList(ctx context.Context, service, title string) (id int64, err error) {
	err = s.db.QueryRowContext(ctx, `INSERT INTO lists (id, service, title) VALUES (`+newList+`, ?, ?)
		ON CONFLICT (service, title) WHERE remote_id = '' DO UPDATE SET title = title RETURNING id`, service, title).Scan(&id)
	return id, err
}

// RenameList gives a list a title, for its service to be sent.
func (s *Store) RenameList(ctx context.Context, id int64, title string) error {
	return s.exec(ctx, `UPDATE lists SET title = ?1, renamed = 1 WHERE id = ?2 AND title != ?1`, title, id)
}

// RenameSent keeps that a list's service has its title, unless the reader has changed it since.
func (s *Store) RenameSent(ctx context.Context, l List) error {
	return s.exec(ctx, `UPDATE lists SET renamed = 0 WHERE id = ? AND title = ?`, l.ID, l.Title)
}

// DeletedFrom is the service of a list deleted from here, by its ID as in an address, or sql.ErrNoRows.
func (s *Store) DeletedFrom(ctx context.Context, id string) (service string, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT service FROM deleted WHERE list_id = ?`, id).Scan(&service)
	return service, err
}

// TakeList takes in a list just read from a service, as the one here with an ID or as a new one for 0, and
// gives whether it is here. One deleted from here since it was read, or that the service still shows, stays
// deleted.
func (s *Store) TakeList(ctx context.Context, service string, id int64, l List) (bool, error) {
	const gone = ` EXISTS (SELECT 1 FROM deleted WHERE service = ? AND remote_id = ?)`
	var taken int64
	var err error
	if id == 0 {
		taken, err = s.affects(ctx, `INSERT INTO lists (id, service, remote_id, parents, title, editable, owned) SELECT `+newList+`, ?, ?, ?, ?, ?, ? WHERE NOT`+gone,
			service, l.Remote, l.Parents, l.Title, l.Editable, l.Owned, service, l.Remote)
	} else {
		taken, err = s.affects(ctx, `UPDATE lists SET remote_id = ?, parents = ?, title = CASE WHEN renamed THEN title ELSE ? END, editable = ?, owned = ? WHERE id = ? AND NOT`+gone,
			l.Remote, l.Parents, l.Title, l.Editable, l.Owned, id, service, l.Remote)
	}
	if err != nil {
		return false, err
	}
	return taken > 0, s.exec(ctx, `INSERT OR REPLACE INTO nested SELECT id, ? FROM lists WHERE service = ? AND remote_id = ?`, l.Parent, service, l.Remote)
}

// MadeList keeps the ID a list was made with in its service, and gives whether it is still here.
func (s *Store) MadeList(ctx context.Context, l List, remote string) (bool, error) {
	kept, err := s.affects(ctx, `UPDATE lists SET remote_id = ?, renamed = title != ?, read_at = ? WHERE id = ?`, remote, l.Title, time.Now().Unix(), l.ID)
	return kept > 0, err
}

// DropList removes a list that its service no longer has.
func (s *Store) DropList(ctx context.Context, id int64) error {
	return s.exec(ctx, `DELETE FROM lists WHERE id = ?`, id)
}

// DropLists removes all of a service's lists, as it has none.
func (s *Store) DropLists(ctx context.Context, service string) error {
	return s.exec(ctx, `DELETE FROM lists WHERE service = ?`, service)
}

// PruneLists removes what is left of lists that went.
func (s *Store) PruneLists(ctx context.Context) error {
	for _, statement := range []string{
		`DELETE FROM entries WHERE list_id NOT IN (SELECT id FROM lists)`,
		`DELETE FROM nested WHERE list_id NOT IN (SELECT id FROM lists)`,
		`DELETE FROM changes WHERE list_id NOT IN (SELECT id FROM lists WHERE editable = 1)`,
		`DELETE FROM refusals WHERE list_id != 0 AND list_id NOT IN (SELECT id FROM lists)`,
	} {
		if err := s.exec(ctx, statement); err != nil {
			return err
		}
	}
	return nil
}

// HasEntries is whether anything is held of a service's list, by its ID there.
func (s *Store) HasEntries(ctx context.Context, service, remote string) (bool, error) {
	return s.is(ctx, `SELECT EXISTS (SELECT 1 FROM entries JOIN lists ON id = list_id WHERE service = ? AND remote_id = ?)`, service, remote)
}

// Adding keeps that adding an entry was tried, and gives whether the reader still wants it.
func (s *Store) Adding(ctx context.Context, c Change) (bool, error) {
	n, err := s.affects(ctx, `UPDATE changes SET sent = 1 WHERE list_id = ? AND url = ? AND wanted = 1`, c.List.ID, c.URL)
	return n > 0, err
}

// Added keeps an item's entry in a service's list under its key there. If the reader put it there
// elsewhere, undoing the press here must not remove it.
func (s *Store) Added(ctx context.Context, c Change, i Item, key string, elsewhere bool) error {
	if err := s.exec(ctx, `INSERT OR REPLACE INTO entries (list_id, key, url, title, section, at, position)
		SELECT id, ?2, ?3, ?4, ?5, ?6, -1 FROM lists WHERE id = ?1`, c.List.ID, key, c.URL, i.Title, i.Section, i.At.Unix()); err != nil {
		return err
	}
	if elsewhere {
		return s.exec(ctx, `DELETE FROM changes WHERE list_id = ? AND url = ?`, c.List.ID, c.URL)
	}
	return s.Done(ctx, c)
}

// Keys are those of a changed entry in its list.
func (s *Store) Keys(ctx context.Context, c Change) ([]string, error) {
	var joined string
	err := s.db.QueryRowContext(ctx, `SELECT IFNULL(GROUP_CONCAT(key, ' '), '') FROM entries WHERE list_id = ? AND url = ?`, c.List.ID, c.URL).Scan(&joined)
	return strings.Fields(joined), err
}

// Removed keeps that an entry is out of its service's list. Adding it again from here starts afresh.
func (s *Store) Removed(ctx context.Context, c Change) error {
	return s.each(ctx, []any{c.List.ID, c.URL},
		`DELETE FROM entries WHERE list_id = ?1 AND url = ?2`,
		`UPDATE changes SET sent = 0 WHERE list_id = ?1 AND url = ?2`,
		`DELETE FROM changes WHERE list_id = ?1 AND url = ?2 AND wanted = 0`)
}

// Shelve bookmarks and likes an item, and adds it to a Karakeep list.
func (s *Store) Shelve(ctx context.Context, l List, i Item) error {
	return s.together(ctx, func(exec execute) error {
		err := bookmarkListed(exec, i)
		if err == nil {
			err = want(exec, l, i.URL, i.ID, true)
		}
		if err != nil {
			return err
		}
		return like(exec, i.ID)
	})
}

// Move adds an item to a list instead of the one shown and those nested in it, where QueueOwn is the Today
// playlist. It leaves them only once the service has it in the other, as SettleMoves checks. Without any
// holding it, nothing changes. A video now in a playlist is liked, unless the reader rated it or took its like back.
func (s *Store) Move(ctx context.Context, i Item, from int64, to List) (bool, error) {
	var holders []int64
	if from == QueueOwn && i.Source == "youtube" && i.Watch == "later" {
		holders = append(holders, QueueOwn)
	}
	lists, err := s.lists(ctx, `editable = 1 AND service = ? AND id != ? AND id IN (SELECT id FROM `+within+` WHERE top = ?)
		AND id IN (SELECT list_id FROM `+held+` WHERE url = ?)`, to.Service, to.ID, from, i.URL)
	if err != nil {
		return false, err
	}
	for _, l := range lists {
		holders = append(holders, l.ID)
	}
	if len(holders) == 0 {
		return false, nil
	}
	return true, s.together(ctx, func(exec execute) error {
		if to.Service == "karakeep" {
			if err := bookmarkListed(exec, i); err != nil {
				return err
			}
		}
		if err := want(exec, to, i.URL, i.ID, true); err != nil {
			return err
		}
		for _, id := range holders {
			// Any still on their way to a list it now leaves go straight to the new one.
			if id != QueueOwn {
				if _, err := exec(`UPDATE moves SET to_id = ? WHERE to_id = ? AND url = ?`, to.ID, id, i.URL); err != nil {
					return err
				}
			}
			if _, err := exec(`INSERT OR REPLACE INTO moves (list_id, url, to_id) VALUES (?, ?, ?)`, id, i.URL, to.ID); err != nil {
				return err
			}
		}
		_, err := exec(likePlaylisted+` AND id = ?`, i.ID)
		return err
	})
}

// SettleMoves takes entries out of the service's lists they moved from once they are in the other, and gives
// whether there were any. A move ends without that if the other list lost its entry or went.
func (s *Store) SettleMoves(ctx context.Context, service string) (settled bool, err error) {
	if err := s.exec(ctx, `DELETE FROM moves WHERE CASE list_id WHEN 0 THEN url NOT IN (SELECT url FROM items WHERE watch = 'later')
		ELSE list_id NOT IN (SELECT id FROM lists WHERE editable = 1) END OR (to_id, url) NOT IN (SELECT list_id, url FROM entries UNION SELECT list_id, url FROM changes)`); err != nil {
		return false, err
	}
	moved, err := s.lists(ctx, `service = ? AND id IN (SELECT list_id FROM moves)`, service)
	if err != nil {
		return false, err
	}
	for _, l := range moved {
		var encoded string
		var urls []string
		if err := s.db.QueryRowContext(ctx, `SELECT json_group_array(url) FROM moves
			WHERE list_id = ? AND (to_id, url) NOT IN (SELECT list_id, url FROM changes)`, l.ID).Scan(&encoded); err != nil {
			return settled, err
		}
		if err := json.Unmarshal([]byte(encoded), &urls); err != nil {
			return settled, err
		}
		for _, url := range urls {
			if err := s.Want(ctx, l, url, 0, false); err != nil {
				return settled, err
			}
			settled = true
		}
	}
	return settled, nil
}

// Placed are which lists hold the addresses, where those in QueueOwn are on their way to a playlist.
func (s *Store) Placed(ctx context.Context, addresses []string) (map[Filing]bool, error) {
	encoded, err := array(addresses)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT list_id, url FROM (SELECT * FROM `+held+` UNION ALL SELECT list_id, url FROM moves WHERE list_id = 0)
		WHERE url IN (SELECT value FROM json_each(?))`, encoded)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	placed := map[Filing]bool{}
	for rows.Next() {
		var f Filing
		if err := rows.Scan(&f.List, &f.URL); err != nil {
			return nil, err
		}
		placed[f] = true
	}
	return placed, rows.Err()
}

// EntryItem is the item for an entry of a service's list, stored first if there is none. It keeps the entry's
// address, as another would make a second bookmark. One in Karakeep or a YouTube playlist starts liked.
func (s *Store) EntryItem(ctx context.Context, url, service string) (Item, error) {
	i, err := s.EntryOf(ctx, url, service)
	if err != nil || i.ID != 0 {
		return i, err
	}
	return s.Keep(ctx, i)
}

// EntryOf is the same without storing it, so it has no ID if there is none.
func (s *Store) EntryOf(ctx context.Context, url, service string) (Item, error) {
	items, err := s.items(ctx, "CASE WHEN "+isMedia+" THEN source ELSE 'karakeep' END = ? AND url = ?", service, url)
	if err != nil || len(items) > 0 {
		return lastBookmarked(items, err)
	}
	i, from := Item{Source: "link", ExternalID: url, URL: url}, inKarakeep
	if service != "karakeep" {
		i.Source, i.ExternalID = service, PlaylistVideo+i.Video()
		if service == "podcast" {
			i.ExternalID = strings.TrimPrefix(url, EpisodeURL)
		}
		from = `(SELECT url, entries.title, section, at FROM entries JOIN lists ON lists.id = list_id WHERE service = '` + service + `')`
	}
	var at int64
	if err := s.db.QueryRowContext(ctx, `SELECT title, section, at FROM `+from+` WHERE url = ? ORDER BY at DESC`, url).Scan(&i.Title, &i.Section, &at); err != nil {
		return Item{}, err
	}
	i.At = time.Unix(at, 0)
	return i, nil
}
