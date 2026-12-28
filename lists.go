package main

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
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
	maxListTitle = 100 // Karakeep's limit; YouTube's is longer.
	// The list shown, for cards on pages that aren't a list's. Lists from the services start at 1.
	noList   = int64(-1)
	queueOwn = int64(0) // The Today playlist behind Queue, which isn't among the lists.
)

// newList is an ID no list has had, so that a page left open can't change another list.
const newList = `(SELECT MAX(id) + 1 FROM (SELECT id FROM lists UNION ALL SELECT list_id FROM deleted))`

// inQueue are the videos in the Today playlist as the reader last left it, without those on their way to a playlist.
const inQueue = `watch = 'later' AND source != 'podcast' AND url NOT IN (SELECT url FROM moves WHERE list_id = 0)`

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

// list is one of the reader's YouTube or Pocket Casts playlists or Karakeep lists.
type list struct {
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
	Label    string  // The shortest name telling it apart from the others.
}

// Name is the list's title after those of the lists it is nested in.
func (l list) Name() string { return l.Parents + l.Title }

// Address is the list's page: YouTube's own address for a playlist, once it is there.
func (l list) Address() string {
	if l.Service == "youtube" && l.Remote != "" {
		return "/playlist?" + url.Values{"list": {l.Remote}}.Encode()
	}
	return "/lists/" + itoa(l.ID)
}

// entry is a story or video in a list.
type entry struct {
	Key     string // Its ID in the list.
	URL     string
	Title   string
	Section string // Its channel or site.
	Channel string // The ID of a video's channel, or "".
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
	// delete succeeds if the list has already gone there.
	delete(ctx context.Context, remote string) error
	// find gives the item's key in a list, or "" when it isn't there.
	find(ctx context.Context, remote string, i item) (key string, err error)
	add(ctx context.Context, remote string, i item) (key string, err error)
	// remove takes an address out of a list. The keys known for it may be out of date or missing.
	remove(ctx context.Context, remote, url string, keys []string) error
}

func (a *app) shelf(service string) shelf {
	switch service {
	case "podcast":
		return &podcastLists{app: a}
	case "youtube":
		return playlists{a}
	}
	return karakeepLists{a}
}

// errRefused is a service never accepting an entry, such as a deleted video.
var errRefused = errors.New("refused")

// errFull is a refusal because the list holds all it can.
var errFull = fmt.Errorf("%w as it is full", errRefused)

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
	lists, err := a.store.lists(ctx, `service = 'karakeep' AND ? OR service = 'podcast' AND ? OR service = 'youtube' AND ?`, a.karakeep != nil, a.podcasts.connected(ctx), a.youtube != nil && a.youtube.connected(ctx))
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
	if i.Source == "podcast" || i.Source == "youtube" {
		return i.Source
	}
	return "karakeep"
}

// choice is a list in an item's menu.
type choice struct {
	list
	In bool
}

// Holds is whether the list keeps what is in it bookmarked. Karakeep's smart lists don't.
func (l list) Holds() bool { return l.Editable || !l.Owned }

// file gives cards whether they are saved, and the lists their menus show: those they can go
// in, and others that hold them. Those in the list shown also get the ones they can move to.
func (a *app) file(ctx context.Context, groups []group, shown int64) error {
	if err := a.store.nameChannels(ctx, groups); err != nil {
		return err
	}
	var urls []string
	for _, g := range groups {
		for _, c := range g.Cards {
			urls = append(urls, c.URL)
		}
	}
	kept, err := a.kept(ctx, urls...)
	if err != nil {
		return err
	}
	for _, g := range groups {
		for n := range g.Cards {
			c := &g.Cards[n]
			c.Held, c.Kept = kept[c.URL]
		}
	}
	lists, err := a.lists(ctx)
	if err != nil || len(lists) == 0 {
		return err
	}
	encoded, err := json.Marshal(urls)
	if err != nil {
		return err
	}
	rows, err := a.store.db.QueryContext(ctx, `SELECT list_id, url FROM (SELECT * FROM `+held+` UNION ALL SELECT list_id, url FROM moves WHERE list_id = 0)
		WHERE url IN (SELECT value FROM json_each(?))`, string(encoded))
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
			if in[place{queueOwn, c.URL}] && c.Watch == "later" {
				c.Watch = "" // It is on its way to a playlist.
			}
			var holders []int64
			for _, l := range lists {
				if in := in[place{l.ID, c.URL}]; l.Service == c.Shelf() && (l.Editable || in) {
					c.Lists = append(c.Lists, choice{l, in})
					c.Listed = c.Listed || in
				}
			}
			for _, l := range c.Lists {
				if l.In && l.Editable && slices.Contains(l.Above, shown) {
					holders = append(holders, l.ID)
				}
			}
			if shown == queueOwn && c.Watch == "later" && c.Shelf() == "youtube" {
				holders = append(holders, queueOwn)
			}
			for _, l := range c.Lists {
				if len(holders) > 0 && l.Editable && !slices.Equal(holders, []int64{l.ID}) {
					c.From, c.Moves = shown, append(c.Moves, l)
				}
			}
		}
	}
	return rows.Err()
}

// queueService is a service whose videos or episodes Queue holds.
type queueService struct {
	Label, Name string
	Kind        string // What its places are, in the plural.
	items       func(*app, context.Context) ([]item, error)
	places      func(*app, context.Context, view, []list) ([]place, error)
}

// queueServices are the sections of Queue's sidebar, in its order.
var queueServices = []queueService{
	{"YouTube", "youtube", "Playlists", (*app).watching, (*app).playlistPlaces},
	{"Pocket Casts", "podcast", "Up Next & Playlists", (*app).listening, (*app).podcastPlaces},
}

func queueLabel(name string) string {
	for _, s := range queueServices {
		if s.Name == name {
			return s.Label
		}
	}
	return "Queue"
}

// queue is what is kept in one service, or in every one for "", the newest first, and its heading.
func (a *app) queue(ctx context.Context, only string) (items []item, heading string, err error) {
	for _, s := range queueServices {
		if only != "" && s.Name != only {
			continue
		}
		kept, err := s.items(a, ctx)
		if err != nil {
			return nil, "", err
		}
		items = append(items, kept...)
	}
	newest(items)
	return items, queueLabel(only), nil
}

// queuePlaces is Queue's sidebar: everything, then each service with its own places under it.
func (a *app) queuePlaces(r *http.Request, v view, lists []list) ([]sideSection, error) {
	at := func(service string) option {
		return option{queueLabel(service), view{Source: "queue", Queued: service, Sort: v.Sort}.address(), v.Source == "queue" && v.Queued == service}
	}
	everything := place{option: at(""), Source: "queue"}
	everything.Label = "Everything"
	var services []place
	for _, s := range queueServices {
		items, err := s.items(a, r.Context())
		if err != nil {
			return nil, err
		}
		p := place{option: at(s.Name), Count: len(items), Source: s.Name, Kind: s.Kind, Fold: "queue-" + s.Name}
		p.Folded = folded(r, p.Fold)
		if p.Places, err = s.places(a, r.Context(), v, lists); err != nil {
			return nil, err
		}
		everything.Count += p.Count
		services = append(services, p)
	}
	return []sideSection{{Label: "Queue", Places: append([]place{everything}, services...)}}, nil
}

// playlistPlaces are the Today playlist and then the others.
func (a *app) playlistPlaces(ctx context.Context, v view, lists []list) ([]place, error) {
	own, err := a.ownQueue(ctx)
	if err != nil {
		return nil, err
	}
	today := place{option: option{playlistTitle, view{Source: "own", Sort: v.Sort}.address(), v.Source == "own"}, Count: len(own)}
	return append([]place{today}, listPlaces(lists, "youtube", v)...), nil
}

// contents are the entries of a list and those nested in it, each address once, after those just
// added. One list's are in its order, and several's by when they were added. Ones that aren't items
// here have no ID.
func (a *app) contents(ctx context.Context, l list) ([]item, error) {
	items, err := a.store.items(ctx, `url IN (SELECT url FROM `+held+` WHERE list_id IN (SELECT id FROM `+within+` WHERE top = ?)) AND CASE WHEN `+isMedia+` THEN source ELSE 'karakeep' END = ?`, l.ID, l.Service)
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
		if l.Service != "karakeep" {
			i.Source = l.Service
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

// newest sorts videos by when they were published.
func newest(items []item) {
	slices.SortStableFunc(items, func(x, y item) int { return y.At.Compare(x.At) })
}

// watching is every video in Queue: those in the Today playlist and in the others, each video once and the newest first. Those
// that aren't items here have no ID.
func (a *app) watching(ctx context.Context) ([]item, error) {
	if a.youtube == nil || !a.youtube.connected(ctx) {
		return a.store.items(ctx, "watch = 'later' AND source != 'podcast'")
	}
	items, err := a.store.items(ctx, `watch = 'later' AND source != 'podcast' OR source = 'youtube' AND url IN (SELECT url FROM `+held+` JOIN lists ON lists.id = list_id WHERE service = 'youtube')`)
	if err != nil {
		return nil, err
	}
	rows, err := a.store.db.QueryContext(ctx, `SELECT url, entries.title, section, MAX(at) FROM entries JOIN lists ON lists.id = list_id
		WHERE service = 'youtube' AND (list_id, url) NOT IN (SELECT list_id, url FROM changes WHERE wanted = 0) GROUP BY url`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		i := item{Source: "youtube"}
		var at int64
		if err := rows.Scan(&i.URL, &i.Title, &i.Section, &at); err != nil {
			return nil, err
		}
		i.At = time.Unix(at, 0)
		items = append(items, i)
	}
	items = eachVideo(items)
	newest(items)
	return items, rows.Err()
}

// eachVideo keeps one item for each video: a video from YouTube over a story linking to it, and
// then one that Queue was pressed on.
func eachVideo(items []item) []item {
	rank := func(i item) int {
		n := 0
		if i.Source != "youtube" {
			n = 2
		}
		if i.Watch != "later" {
			n++
		}
		return n
	}
	slices.SortStableFunc(items, func(x, y item) int { return cmp.Compare(rank(x), rank(y)) })
	seen := map[string]bool{}
	return slices.DeleteFunc(items, func(i item) bool {
		again := seen[i.Video()]
		seen[i.Video()] = true
		return again
	})
}

// ownQueue is what is in the Today playlist, the newest first.
func (a *app) ownQueue(ctx context.Context) ([]item, error) {
	items, err := a.store.items(ctx, inQueue)
	items = eachVideo(items)
	newest(items)
	return items, err
}

// want keeps what the reader wants of an entry, for syncLists to carry out.
func (a *app) want(ctx context.Context, l list, url string, item int64, wanted bool) error {
	err := a.store.together(ctx, func(exec execute) error { return want(exec, l, url, item, wanted) })
	a.syncSoon(l.Service)
	return err
}

func want(exec execute, l list, url string, item int64, wanted bool) error {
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
	}
	if err == nil {
		_, err = exec(`DELETE FROM moves WHERE list_id = ? AND url = ?`, l.ID, url)
	}
	if err == nil {
		_, err = exec(`DELETE FROM refusals WHERE list_id = ? AND url = ?`, l.ID, url)
	}
	return err
}

// entryItem is the item for a list's entry, stored first if there is none. It keeps the entry's
// address, as another would make a second bookmark.
func (a *app) entryItem(ctx context.Context, url, service string) (item, error) {
	items, err := a.store.items(ctx, "CASE WHEN "+isMedia+" THEN source ELSE 'karakeep' END = ? AND url = ?", service, url)
	if err != nil {
		return item{}, err
	}
	if len(items) > 0 {
		return slices.MaxFunc(items, func(x, y item) int { return cmp.Compare(x.Bookmarked, y.Bookmarked) }), nil
	}
	i, from := item{Source: "link", ExternalID: url, URL: url}, inKarakeep
	if service != "karakeep" {
		i.Source, i.ExternalID = service, playlistVideo+i.Video()
		if service == "podcast" {
			i.ExternalID = strings.TrimPrefix(url, episodeURL)
		}
		from = `(SELECT url, entries.title, section, at FROM entries JOIN lists ON lists.id = list_id WHERE service = '` + service + `')`
	}
	var at int64
	if err := a.store.db.QueryRowContext(ctx, `SELECT title, section, at FROM `+from+` WHERE url = ? ORDER BY at DESC`, url).Scan(&i.Title, &i.Section, &at); err != nil {
		return item{}, err
	}
	i.At = time.Unix(at, 0)
	return a.keep(ctx, i)
}

// bookmarkListed bookmarks an item going in a Karakeep list. One already in Karakeep keeps its
// bookmark there, and when that was added.
func bookmarkListed(exec execute, i item) error {
	if _, err := exec(`INSERT INTO bookmarks (item_id, wanted, at, bookmark_id, created)
		SELECT ?1, 1, at * 1000, key, EXISTS (SELECT 1 FROM bookmarks WHERE bookmark_id = key AND created = 1)
		FROM `+inKarakeep+` WHERE url = ?2 ORDER BY at DESC LIMIT 1
		ON CONFLICT (item_id) DO UPDATE SET wanted = 1, at = CASE WHEN wanted THEN at ELSE excluded.at END,
		created = CASE WHEN bookmark_id = '' THEN excluded.created ELSE created = 1 END,
		bookmark_id = CASE WHEN bookmark_id = '' THEN excluded.bookmark_id ELSE bookmark_id END`, i.ID, i.URL); err != nil {
		return err
	}
	if _, err := exec(unsent("star", "source = 'feed' AND IFNULL((SELECT value FROM synced WHERE item_id = ?1 AND kind = 'star'), 0) = 0"), i.ID); err != nil {
		return err
	}
	return bookmark(exec, i.ID)
}

// posted is the item a form is about: the one in its path, or for an ID of 0 the entry it names.
func (a *app) posted(r *http.Request) (item, error) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if url := r.FormValue("url"); id == 0 && url != "" {
		return a.entryItem(r.Context(), url, item{Source: r.FormValue("source")}.Shelf())
	}
	return a.store.item(r.Context(), id)
}

// moveItem moves an item to another list from the one shown and those nested in it. It leaves them
// only once the service has it in the other, as settleMoves checks.
func (a *app) moveItem(w http.ResponseWriter, r *http.Request) {
	from, err := strconv.ParseInt(r.FormValue("from"), 10, 64)
	if err != nil {
		http.Error(w, "Bad request", http.StatusBadRequest)
		return
	}
	i, err := a.posted(r)
	var to list
	if err == nil {
		to, err = a.list(r.Context(), r.FormValue("to"))
	}
	if err == nil && (!to.Editable || to.Service != i.Shelf()) {
		err = sql.ErrNoRows
	}
	var holders []int64
	if from == queueOwn && i.Source == "youtube" && i.Watch == "later" {
		holders = append(holders, queueOwn)
	}
	if err == nil {
		var lists []list
		lists, err = a.store.lists(r.Context(), `editable = 1 AND service = ? AND id != ? AND id IN (SELECT id FROM `+within+` WHERE top = ?)
			AND id IN (SELECT list_id FROM `+held+` WHERE url = ?)`, to.Service, to.ID, from, i.URL)
		for _, l := range lists {
			holders = append(holders, l.ID)
		}
	}
	if err == nil && len(holders) > 0 {
		if to.Service == "karakeep" {
			err = a.store.together(r.Context(), func(exec execute) error { return bookmarkListed(exec, i) })
		}
		if err == nil {
			err = a.want(r.Context(), to, i.URL, i.ID, true)
		}
		for _, id := range holders {
			// Any still on their way to a list it now leaves go straight to the new one.
			if err == nil && id != queueOwn {
				err = a.store.exec(r.Context(), `UPDATE moves SET to_id = ? WHERE to_id = ? AND url = ?`, to.ID, id, i.URL)
			}
			if err == nil {
				err = a.store.exec(r.Context(), `INSERT OR REPLACE INTO moves (list_id, url, to_id) VALUES (?, ?, ?)`, id, i.URL, to.ID)
			}
		}
		a.syncSoon(to.Service)
	}
	if err != nil {
		fail(w, err)
		return
	}
	changed(w, r, i.ID)
}

// settleMoves takes entries out of the service's lists they moved from once they are in the other. A
// move ends without that if the other list lost its entry or went.
func (a *app) settleMoves(ctx context.Context, service string) error {
	if err := a.store.exec(ctx, `DELETE FROM moves WHERE CASE list_id WHEN 0 THEN url NOT IN (SELECT url FROM items WHERE watch = 'later')
		ELSE list_id NOT IN (SELECT id FROM lists WHERE editable = 1) END OR (to_id, url) NOT IN (SELECT list_id, url FROM entries UNION SELECT list_id, url FROM changes)`); err != nil {
		return err
	}
	moved, err := a.store.lists(ctx, `service = ? AND id IN (SELECT list_id FROM moves)`, service)
	if err != nil {
		return err
	}
	for _, l := range moved {
		var encoded string
		var urls []string
		if err := a.store.db.QueryRowContext(ctx, `SELECT json_group_array(url) FROM moves
			WHERE list_id = ? AND (to_id, url) NOT IN (SELECT list_id, url FROM changes)`, l.ID).Scan(&encoded); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(encoded), &urls); err != nil {
			return err
		}
		for _, url := range urls {
			if err := a.want(ctx, l, url, 0, false); err != nil {
				return err
			}
		}
	}
	if service == "youtube" {
		return a.leaveQueue(ctx)
	}
	return nil
}

// leaveQueue takes videos out of the Today playlist that are now in the one they moved to. YouTube
// and Miniflux hear of it only then, as from a press.
func (a *app) leaveQueue(ctx context.Context) error {
	const moved = `url IN (SELECT url FROM moves WHERE list_id = 0 AND (to_id, url) NOT IN (SELECT list_id, url FROM changes))`
	items, err := a.store.items(ctx, `watch = 'later' AND `+moved)
	if err != nil || len(items) == 0 {
		return err
	}
	if err := a.store.together(ctx, func(exec func(string, ...any) (int64, error)) error {
		for _, i := range items {
			// The reader may have pressed Queue or Watched since.
			left, err := exec(`UPDATE items SET watch = '' WHERE id = ? AND watch = 'later' AND `+moved, i.ID)
			if err != nil {
				return err
			}
			if left == 0 {
				continue
			}
			for _, statement := range []string{unsent("later", "TRUE"), unsent("star", "source = 'youtube'")} {
				if _, err := exec(statement, i.ID); err != nil {
					return err
				}
			}
		}
		_, err := exec(`DELETE FROM moves WHERE list_id = 0 AND url NOT IN (SELECT url FROM items WHERE watch = 'later')`)
		return err
	}); err != nil {
		return err
	}
	go a.sendPresses()
	return nil
}

func (a *app) syncSoon(service string) {
	switch service {
	case "karakeep":
		a.karakeep.sync()
	case "podcast":
		a.podcasts.sync()
	case "youtube":
		a.youtube.sync()
	}
}

// fileItem adds an item to a list or removes it, from the item's menu. Adding it to a Karakeep list
// bookmarks and likes it too.
func (a *app) fileItem(w http.ResponseWriter, r *http.Request) {
	add := r.FormValue("add")
	i, err := a.posted(r)
	var l list
	if err == nil {
		l, err = a.list(r.Context(), cmp.Or(add, r.FormValue("remove")))
	}
	if err == nil && l.Service != i.Shelf() {
		err = sql.ErrNoRows
	}
	if err == nil && l.Service == "karakeep" && add != "" {
		err = a.store.together(r.Context(), func(exec execute) error {
			err := bookmarkListed(exec, i)
			if err == nil {
				err = want(exec, l, i.URL, i.ID, true)
			}
			if err != nil {
				return err
			}
			return a.like(exec, i.ID)
		})
		a.syncSoon(l.Service)
	} else if err == nil {
		err = a.want(r.Context(), l, i.URL, i.ID, add != "")
	}
	if err != nil {
		fail(w, err)
		return
	}
	changed(w, r, i.ID)
}

func (a *app) renameList(w http.ResponseWriter, r *http.Request) {
	l, err := a.ownList(r)
	if err != nil {
		fail(w, err)
		return
	}
	title, ok := listTitle(w, r)
	if !ok {
		return
	}
	if err := a.store.exec(r.Context(), `UPDATE lists SET title = ?1, renamed = 1 WHERE id = ?2 AND title != ?1`, title, l.ID); err != nil {
		fail(w, err)
		return
	}
	a.syncSoon(l.Service)
	http.Redirect(w, r, view{List: &l, Sort: cameFrom(r).Query().Get("sort")}.address(), http.StatusSeeOther)
}

// ownList is the list in a request's path, if it can be renamed and deleted.
func (a *app) ownList(r *http.Request) (list, error) {
	l, err := a.list(r.Context(), r.PathValue("id"))
	if err == nil && !l.Owned {
		err = sql.ErrNoRows
	}
	return l, err
}

// manageList is a page to rename a list, or to delete it after asking first.
func (a *app) manageList(deleting bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		l, err := a.ownList(r)
		if err != nil {
			fail(w, err)
			return
		}
		a.showManage(w, r, http.StatusOK, l, deleting, "")
	}
}

func (a *app) showManage(w http.ResponseWriter, r *http.Request, code int, l list, deleting bool, failed string) {
	look, done := chooseLook(w, r, view{List: &l}, "thumbnails", "zoom")
	if done {
		return
	}
	var places []sideSection
	lists, err := a.lists(r.Context())
	if err == nil && l.Service != "karakeep" {
		places, err = a.queuePlaces(r, view{List: &l}, lists)
	} else if err == nil {
		places, err = a.places(r, view{}, "", midnight(time.Now()))
	}
	if err != nil {
		fail(w, err)
		return
	}
	title := "Rename "
	if deleting {
		title = "Delete "
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	a.render(w, "list.gohtml", map[string]any{
		"Deleting": deleting, "Failed": failed, "List": l, "Look": look, "Places": places,
		"Queue": l.Service != "karakeep", "Saved": l.Service == "karakeep", "Title": title + l.Title + " · Today",
	})
}

// deleteList deletes a list there and then here, or says why it is still in both.
func (a *app) deleteList(w http.ResponseWriter, r *http.Request) {
	home := map[string]string{"karakeep": "/saved", "youtube": "/queue"}
	l, err := a.ownList(r)
	if errors.Is(err, sql.ErrNoRows) {
		// Pressing twice deletes it once.
		var service string
		if a.store.db.QueryRowContext(r.Context(), `SELECT service FROM deleted WHERE list_id = ?`, r.PathValue("id")).Scan(&service) == nil {
			http.Redirect(w, r, home[service], http.StatusSeeOther)
			return
		}
	}
	if err != nil {
		fail(w, err)
		return
	}
	// Leaving the page doesn't stop it halfway.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 30*time.Second)
	defer cancel()
	if l.Remote != "" {
		err = a.shelf(l.Service).delete(ctx, l.Remote)
	}
	if err != nil {
		log.Printf("Deleting a list: %v", err)
		a.showManage(w, r, http.StatusBadGateway, l, true, l.Host()+" didn't delete it, so it is still here. Try again shortly.")
		return
	}
	forgotten, err := a.store.forget(ctx, l)
	if err != nil {
		fail(w, err)
		return
	}
	if !forgotten { // It was made there since it was looked up.
		a.showManage(w, r, http.StatusConflict, l, true, "It was still being added to "+l.Host()+". Try again.")
		return
	}
	http.Redirect(w, r, home[l.Service], http.StatusSeeOther)
}

// Host names the list's service.
func (l list) Host() string {
	return map[string]string{"karakeep": "Karakeep", "podcast": "Pocket Casts", "youtube": "YouTube"}[l.Service]
}

// forget drops a deleted list with all that was still to be sent for it. Entries on their way to it
// stay where they were, and the lists nested in it move to the top, as they do in Karakeep.
func (s *store) forget(ctx context.Context, l list) (bool, error) {
	forgotten := false
	err := s.together(ctx, func(exec func(string, ...any) (int64, error)) error {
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
	err := a.store.db.QueryRowContext(r.Context(), `INSERT INTO lists (id, service, title) VALUES (`+newList+`, ?, ?)
		ON CONFLICT (service, title) WHERE remote_id = '' DO UPDATE SET title = title RETURNING id`, service, title).Scan(&id)
	if err != nil {
		fail(w, err)
		return
	}
	a.syncSoon(service)
	http.Redirect(w, r, list{ID: id}.Address(), http.StatusSeeOther)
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
	if err == nil && (len(created) > 0 || time.Since(*read) >= readEvery[service]) {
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
	if len(remote) == 0 && slices.ContainsFunc(local, func(l list) bool { return l.Remote != "" }) {
		return fmt.Errorf("kept the lists here, as %s gave none", service)
	}
	// One deleted from here since it was read, or that the service still shows, stays deleted.
	const gone = ` EXISTS (SELECT 1 FROM deleted WHERE service = ? AND remote_id = ?)`
	for _, r := range remote {
		n := slices.IndexFunc(local, func(l list) bool { return l.Remote == r.Remote })
		if n < 0 { // Made there, perhaps from here by a request whose answer was lost.
			n = slices.IndexFunc(local, func(l list) bool { return l.Remote == "" && l.Title == r.Title })
		}
		if n < 0 {
			err = a.store.exec(ctx, `INSERT INTO lists (id, service, remote_id, parents, title, editable, owned) SELECT `+newList+`, ?, ?, ?, ?, ?, ? WHERE NOT`+gone,
				service, r.Remote, r.Parents, r.Title, r.Editable, r.Owned, service, r.Remote)
		} else {
			var updated sql.Result
			if updated, err = a.store.db.ExecContext(ctx, `UPDATE lists SET remote_id = ?, parents = ?, title = CASE WHEN renamed THEN title ELSE ? END, editable = ?, owned = ? WHERE id = ? AND NOT`+gone,
				r.Remote, r.Parents, r.Title, r.Editable, r.Owned, local[n].ID, service, r.Remote); err == nil {
				if known, _ := updated.RowsAffected(); known > 0 {
					local[n].Remote = r.Remote
				}
			}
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
			kept, err := a.store.db.ExecContext(ctx, `UPDATE lists SET remote_id = ?, renamed = title != ?, read_at = ? WHERE id = ?`, made, l.Title, time.Now().Unix(), l.ID)
			if err != nil {
				return err
			}
			if n, err := kept.RowsAffected(); err == nil && n == 0 { // Deleted here meanwhile.
				err = s.delete(ctx, made)
				if err != nil {
					return err
				}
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

	if err := a.store.exec(ctx, `DELETE FROM refusals WHERE list_id != 0 AND list_id NOT IN (SELECT id FROM lists)`); err != nil {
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
		if err == nil && len(entries) == 0 && remote[n].Size > 0 {
			err = fmt.Errorf("kept the entries of %s here, as %s gave none", l.Title, service)
		}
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
	read, err := tx.ExecContext(ctx, `UPDATE lists SET size = ?, read_at = ? WHERE id = ?`, size, time.Now().Unix(), id)
	if err != nil {
		return err
	}
	if n, err := read.RowsAffected(); err != nil || n == 0 {
		return err // The list was deleted while it was read.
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
	return errors.Join(failed, a.settleMoves(ctx, service))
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
			return errors.Join(a.store.refuse(ctx, c.List.ID, c.URL, err), a.store.done(ctx, c))
		} else if err != nil {
			return err
		}
	}
	if err := a.store.exec(ctx, `INSERT OR REPLACE INTO entries (list_id, key, url, title, section, at, position)
		SELECT id, ?2, ?3, ?4, ?5, ?6, -1 FROM lists WHERE id = ?1`,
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
