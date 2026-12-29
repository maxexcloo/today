package store

import (
	"cmp"
	"context"
	"database/sql"
	"slices"
	"time"
)

const (
	// leaving are the bookmarks about to be deleted there.
	leaving = `(SELECT bookmark_id FROM bookmarks WHERE wanted = 0 AND created != 0)`
	// stillShown leaves out entries of smart lists that go with their bookmarks.
	stillShown = `NOT (key IN ` + leaving + ` AND list_id IN (SELECT id FROM lists WHERE service = 'karakeep' AND editable = 0 AND owned = 1))`
	stillKept  = `(SELECT * FROM kept WHERE key NOT IN ` + leaving + `)`
	// inKarakeep is every link there, once for each list holding it and once as list 0.
	inKarakeep = `(SELECT list_id, key, url, entries.title, section, at FROM entries JOIN lists ON lists.id = list_id WHERE service = 'karakeep' AND ` + stillShown + `
		UNION ALL SELECT 0, key, url, title, section, at FROM ` + stillKept + `)`
	// sorted is every link in one of Karakeep's lists that the reader fills, as far as is known while they are read. One
	// only in a list shared with the reader isn't theirs to sort.
	sorted = `(SELECT url FROM filed UNION SELECT url FROM ` + held + ` JOIN lists ON lists.id = list_id WHERE service = 'karakeep' AND (editable = 1
		OR owned = 0 AND url NOT IN (SELECT url FROM ` + stillKept + ` UNION ALL SELECT url FROM items WHERE ` + isBookmarked + `)))`
	// likeSaved likes what is saved, here or in Karakeep, unless the reader rated it or took its like back.
	likeSaved = `UPDATE items SET rating = 1 WHERE rating = 0 AND NOT ` + isMedia + ` AND NOT ` + isUnliked + `
		AND (` + isBookmarked + ` OR url IN (SELECT url FROM ` + inKarakeep + `))`
)

// Unbookmark takes the bookmark off an item and any others with its link, and the star off an episode. One
// Karakeep holds is to be deleted there, even if it wasn't added here. Only a press may do that.
func (s *Store) Unbookmark(ctx context.Context, id int64) error {
	const marked = `wanted = 1 AND item_id IN (SELECT id FROM items WHERE url = (SELECT url FROM items WHERE id = ?1))`
	return s.each(ctx, []any{id},
		`INSERT OR REPLACE INTO unsent (item_id, kind) SELECT id, 'star' FROM items WHERE source = 'feed' AND (id = ?1 OR id IN (SELECT item_id FROM bookmarks WHERE `+marked+`))`,
		`INSERT OR REPLACE INTO unsent (item_id, kind) SELECT id, 'starred' FROM items WHERE `+isPodcast+` AND (id = ?1 OR id IN (SELECT item_id FROM bookmarks WHERE `+marked+`))`,
		`UPDATE bookmarks SET wanted = 0, created = CASE WHEN created = 0 AND bookmark_id != '' THEN 2 ELSE created END WHERE `+marked,
		`INSERT INTO bookmarks (item_id, wanted, at, bookmark_id, created)
			SELECT ?1, 0, at * 1000, key, 2 FROM `+stillKept+` WHERE url = (SELECT url FROM items WHERE id = ?1) ORDER BY at DESC LIMIT 1
			ON CONFLICT (item_id) DO UPDATE SET bookmark_id = excluded.bookmark_id, created = 2 WHERE wanted = 0 AND created = 0`)
}

// Saved is everything bookmarked here or in Karakeep, each address once and the newest
// bookmark first. Entries that aren't items here have no ID, and are liked as they will be once they are.
func (s *Store) Saved(ctx context.Context) ([]Item, error) {
	items, err := s.items(ctx, isBookmarked+` OR NOT `+isMedia+` AND url IN
		(SELECT url FROM `+held+` JOIN lists ON lists.id = list_id WHERE service = 'karakeep' UNION ALL SELECT url FROM `+stillKept+`)`)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT url, title, section, MAX(at) FROM `+inKarakeep+`
		WHERE (list_id, url) NOT IN (SELECT list_id, url FROM changes WHERE wanted = 0) GROUP BY url`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	added := map[string]int64{}
	for rows.Next() {
		i := Item{Source: "feed", Rating: 1}
		var at int64
		if err := rows.Scan(&i.URL, &i.Title, &i.Section, &at); err != nil {
			return nil, err
		}
		i.At, added[i.URL] = time.Unix(at, 0), at
		items = append(items, i)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sorted, err := s.sorted(ctx)
	if err != nil {
		return nil, err
	}
	// Of those with the same address, keep one bookmarked here, or else an item over an entry.
	slices.SortStableFunc(items, func(x, y Item) int { return cmp.Compare(y.Bookmarked, x.Bookmarked) })
	seen := map[string]bool{}
	items = slices.DeleteFunc(items, func(i Item) bool {
		again := seen[i.URL]
		seen[i.URL] = true
		return again
	})
	when := func(i Item) int64 { return cmp.Or(i.Bookmarked/1000, added[i.URL], i.At.Unix()) }
	slices.SortStableFunc(items, func(x, y Item) int { return cmp.Compare(when(y), when(x)) })
	for n, i := range items {
		_, there := added[i.URL]
		items[n].Karakeep = there || i.Source != "podcast" // An episode saved here is only starred in Pocket Casts.
		items[n].Unsorted = items[n].Karakeep && !sorted[i.URL]
	}
	return items, nil
}

// sorted are the links in Karakeep's lists.
func (s *Store) sorted(ctx context.Context) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT url FROM `+sorted)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	links := map[string]bool{}
	for rows.Next() {
		var link string
		if err := rows.Scan(&link); err != nil {
			return nil, err
		}
		links[link] = true
	}
	return links, rows.Err()
}

// bookmarkListed bookmarks an item going in a Karakeep list. One already in Karakeep keeps its
// bookmark there, and when that was added.
func bookmarkListed(exec execute, i Item) error {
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

// bookmark keeps the reader's choice to bookmark an item, for Karakeep to be sent, or for an episode Pocket Casts,
// which stars it.
func bookmark(exec execute, id int64) error {
	marked, err := exec(`INSERT INTO bookmarks (item_id, wanted, at) VALUES (?, 1, ?)
		ON CONFLICT (item_id) DO UPDATE SET wanted = 1, at = CASE WHEN created = 2 THEN at ELSE excluded.at END, created = created = 1 WHERE wanted = 0`, id, time.Now().UnixMilli())
	if err != nil || marked == 0 {
		return err
	}
	if _, err := exec(unsent("star", "source = 'feed'"), id); err != nil {
		return err
	}
	if _, err := exec(unsent("starred", isPodcast), id); err != nil {
		return err
	}
	_, err = exec(unsent("bookmark", "NOT "+isPodcast), id)
	return err
}

// Bookmark keeps that the reader wants an item saved, liking it too unless its link already was.
func (s *Store) Bookmark(ctx context.Context, id int64, already bool) error {
	return s.together(ctx, func(exec execute) error {
		if err := bookmark(exec, id); err != nil || already {
			return err
		}
		return like(exec, id)
	})
}

// SaveLink bookmarks and likes an item, and adds it to a list if one is given.
func (s *Store) SaveLink(ctx context.Context, i Item, l *List) error {
	return s.together(ctx, func(exec execute) error {
		err := bookmark(exec, i.ID)
		if err == nil && l != nil {
			err = want(exec, *l, i.URL, i.ID, true)
		}
		if err != nil {
			return err
		}
		return like(exec, i.ID)
	})
}

// Kept has those of the links that are bookmarked here or in Karakeep, and whether a list there
// holds each, which keeps its bookmark. Smart lists only show bookmarks, so they don't count.
func (s *Store) Kept(ctx context.Context, links ...string) (map[string]bool, error) {
	encoded, err := array(links)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT url, MAX(holds) FROM (
		SELECT url, editable = 1 OR owned = 0 AS holds FROM `+held+` JOIN lists ON lists.id = list_id WHERE service = 'karakeep'
		UNION ALL SELECT url, 0 FROM `+stillKept+` UNION ALL SELECT url, 0 FROM bookmarks JOIN items ON items.id = item_id WHERE wanted = 1)
		WHERE url IN (SELECT value FROM json_each(?)) GROUP BY url`, encoded)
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

// KeepStars saves the episodes Pocket Casts already had starred before a star here meant saved, as it says nothing
// new of those. One saved or taken off here since is left as it is, and so is one with a press still to be sent.
func (s *Store) KeepStars(ctx context.Context) error {
	return s.exec(ctx, `INSERT OR IGNORE INTO bookmarks (item_id, wanted, at) SELECT id, 1, at * 1000 FROM items WHERE `+isPodcast+`
		AND id IN (SELECT item_id FROM synced WHERE kind = 'starred' AND value = 1) AND id NOT IN (SELECT item_id FROM unsent WHERE kind = 'starred')`)
}

// HasBookmarks is whether anything is known to be in Karakeep.
func (s *Store) HasBookmarks(ctx context.Context) (bool, error) {
	return s.is(ctx, `SELECT EXISTS (SELECT 1 FROM kept UNION ALL SELECT 1 FROM bookmarks WHERE bookmark_id != '')`)
}

// SetKept replaces the links in Karakeep with those just read, given the IDs of every bookmark there, and likes
// the items they are. A saved link, which no feed or source names, takes its title there.
func (s *Store) SetKept(ctx context.Context, entries []Entry, ids []string) error {
	encoded, err := array(ids)
	if err != nil {
		return err
	}
	return s.together(ctx, func(exec execute) error {
		if _, err := exec(`DELETE FROM kept WHERE key NOT IN (SELECT value FROM json_each(?))`, encoded); err != nil {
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
		// Karakeep gives the address of one without a title.
		if _, err := exec(`UPDATE items SET title = named.title
			FROM (SELECT url, title, MAX(at) FROM kept WHERE title != '' AND RTRIM(title, '/') != RTRIM(url, '/') GROUP BY url) named
			WHERE source = 'link' AND items.url = named.url AND items.title != named.title`); err != nil {
			return err
		}
		_, err := exec(likeSaved)
		return err
	})
}

// Missing are the bookmarked items whose bookmarks aren't among the IDs of every one in Karakeep.
func (s *Store) Missing(ctx context.Context, ids []string) ([]Item, error) {
	encoded, err := array(ids)
	if err != nil {
		return nil, err
	}
	return s.items(ctx, `id IN (SELECT item_id FROM bookmarks WHERE wanted = 1 AND bookmark_id != '' AND bookmark_id NOT IN (SELECT value FROM json_each(?)))`, encoded)
}

// BookmarksTold forgets the presses on Save up to latest, as Karakeep's bookmarks were read since.
func (s *Store) BookmarksTold(ctx context.Context, latest int64) error {
	return s.exec(ctx, `DELETE FROM unsent WHERE kind = 'bookmark' AND number <= ?`, latest)
}

// Origins of a bookmark in Karakeep, as stored.
const (
	FoundThere = iota // It was there already.
	AddedHere
	PressedOff // Another that the reader pressed off here, until it is deleted there.
)

// BookmarkOf is the ID in Karakeep of an item's bookmark and where that came from.
func (s *Store) BookmarkOf(ctx context.Context, item int64) (id string, origin int, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT bookmark_id, created FROM bookmarks WHERE item_id = ?`, item).Scan(&id, &origin)
	return id, origin, err
}

// BookmarkGone keeps that a bookmark was deleted in Karakeep. The item keeps its place only if the reader
// bookmarked it again since, here or, with again, there, or if it is an episode, whose star is Pocket Casts' to
// keep. Without its ID, any other is found or added afresh.
func (s *Store) BookmarkGone(ctx context.Context, item int64, id string, again bool) error {
	return s.together(ctx, func(exec execute) error {
		removed, err := exec(`UPDATE bookmarks SET bookmark_id = '', created = 0,
			wanted = wanted AND (?3 OR EXISTS (SELECT 1 FROM unsent WHERE item_id = ?1 AND kind = 'bookmark')
			OR EXISTS (SELECT 1 FROM items WHERE id = ?1 AND `+isPodcast+`)) WHERE item_id = ?1 AND bookmark_id = ?2`, item, id, again)
		if err != nil || removed == 0 {
			return err
		}
		_, err = exec(unsent("star", "source = 'feed' AND id NOT IN (SELECT item_id FROM bookmarks WHERE wanted = 1) AND "+isUnlikeStar), item)
		return err
	})
}

// ToBookmark are the items whose bookmarks are still to be added to Karakeep or taken off there. An episode's is
// never added, as saving one stars it in Pocket Casts, but one from before that is still taken off.
func (s *Store) ToBookmark(ctx context.Context) ([]Item, error) {
	return s.items(ctx, `id IN (SELECT item_id FROM bookmarks WHERE wanted != (bookmark_id != '')) AND NOT (`+isPodcast+` AND `+isBookmarked+`)`)
}

// Bookmarking forgets the press on Save. Until the bookmark has an ID it is still to be sent anyway, and once
// it has one, deleting it there counts.
func (s *Store) Bookmarking(ctx context.Context, item int64) error {
	return s.exec(ctx, `DELETE FROM unsent WHERE item_id = ? AND kind = 'bookmark'`, item)
}

// SetBookmark keeps the ID of an item's bookmark in Karakeep. One that was there already may have been
// created here for another item with the same link.
func (s *Store) SetBookmark(ctx context.Context, item int64, id string, added bool) error {
	if added {
		return s.exec(ctx, `UPDATE bookmarks SET bookmark_id = ?, created = 1 WHERE item_id = ?`, id, item)
	}
	return s.exec(ctx, `UPDATE bookmarks SET bookmark_id = ?1,
		created = EXISTS (SELECT 1 FROM bookmarks WHERE bookmark_id = ?1 AND created = 1) WHERE item_id = ?2 AND created != 2`, id, item)
}

// BookmarkDeleted keeps that a bookmark was deleted in Karakeep from here. Others with the same link may have
// been waiting for this too.
func (s *Store) BookmarkDeleted(ctx context.Context, id string) error {
	return s.each(ctx, []any{id},
		`DELETE FROM kept WHERE key = ?1`,
		`DELETE FROM entries WHERE key = ?1 AND list_id IN (SELECT id FROM lists WHERE service = 'karakeep')`,
		`UPDATE bookmarks SET bookmark_id = '', created = 0 WHERE bookmark_id = ?1 AND wanted = 0`)
}

// BookmarkLeft keeps that nothing more is to be done in Karakeep for an item no longer bookmarked.
func (s *Store) BookmarkLeft(ctx context.Context, item int64) error {
	return s.exec(ctx, `UPDATE bookmarks SET bookmark_id = '', created = 0 WHERE item_id = ? AND wanted = 0`, item)
}

// SetAddress keeps a bookmark's own address, which it shows at from now on.
func (s *Store) SetAddress(ctx context.Context, id, address string) error {
	return s.each(ctx, []any{id, address}, `UPDATE entries SET url = ?2 WHERE key = ?1`, `UPDATE kept SET url = ?2 WHERE key = ?1`)
}

// NeedsBookmark is whether a bookmark about to be deleted is wanted again, by its address or for another item.
func (s *Store) NeedsBookmark(ctx context.Context, address, id string) (bool, error) {
	return s.is(ctx, `SELECT EXISTS (SELECT 1 FROM changes WHERE url = ?1 AND wanted = 1) OR EXISTS
		(SELECT 1 FROM bookmarks JOIN items ON items.id = item_id WHERE wanted = 1 AND (bookmark_id = ?2 OR url = ?1))`, address, id)
}

// SeenInList is whether an item's bookmark was seen in a list, so that it is surely the item's.
func (s *Store) SeenInList(ctx context.Context, item int64) (bool, error) {
	return s.is(ctx, `SELECT EXISTS (SELECT 1 FROM bookmarks JOIN entries ON key = bookmark_id WHERE item_id = ?)`, item)
}

// SavedThread is the item for a Hacker News thread that is held only by its own address, such as a bookmark
// in Karakeep when that is set up. It is stored now that it is opened if it wasn't yet.
func (s *Store) SavedThread(ctx context.Context, id string, karakeep bool) (Item, error) {
	from := `SELECT url FROM items WHERE source IN ('feed', 'link') AND url LIKE ?1`
	if karakeep {
		from = `SELECT url FROM (` + from + ` UNION SELECT url FROM ` + inKarakeep + ` WHERE url LIKE ?1)`
	}
	rows, err := s.db.QueryContext(ctx, from+` ORDER BY url`, "%news.ycombinator.com/item?%id="+id+"%")
	if err != nil {
		return Item{}, err
	}
	defer rows.Close()
	held := ""
	for rows.Next() {
		var address string
		if err := rows.Scan(&address); err != nil {
			return Item{}, err
		}
		if ThreadID(address) == id {
			held = address
		}
	}
	if err := rows.Err(); err != nil {
		return Item{}, err
	}
	rows.Close()
	if held == "" {
		return Item{}, sql.ErrNoRows
	}
	return s.EntryItem(ctx, held, "karakeep")
}
