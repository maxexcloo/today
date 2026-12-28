package main

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"
)

// itsOrigin is what an item's page is named by: its subreddit, or the ID of its channel or show. It is
// "" when that isn't known.
const itsOrigin = `CASE source WHEN 'podcast' THEN IFNULL((SELECT show FROM episodes WHERE episodes.item_id = items.id), '')
  WHEN 'reddit' THEN section WHEN 'youtube' THEN IFNULL((SELECT channel FROM videos WHERE videos.url = items.url), '') ELSE '' END`

// follow is a subreddit, channel or show the reader follows. A subreddit's ID is its name.
type follow struct{ ID, Title string }

// follows are those of a source, as last read.
func (s *store) follows(ctx context.Context, source string) ([]follow, error) {
	var follows []follow
	if source == "reddit" {
		names, err := s.setting(ctx, "subreddits")
		for _, name := range strings.Fields(names) {
			follows = append(follows, follow{name, "r/" + name})
		}
		return follows, err
	}
	// Taking the last service of each gives YouTube's own title for a channel rather than Miniflux's.
	rows, err := s.db.QueryContext(ctx, `SELECT id, title, MAX(service) FROM follows WHERE service = ?1 OR ?1 = 'youtube' AND service = 'miniflux' GROUP BY id`, source)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var f follow
		var service string
		if err := rows.Scan(&f.ID, &f.Title, &service); err != nil {
			return nil, err
		}
		f.Title = cmp.Or(f.Title, "Untitled")
		follows = append(follows, f)
	}
	return follows, rows.Err()
}

// setFollows replaces what a service said is followed. Those missing are kept when it gave none, or not
// the whole list, and so is a title.
func (s *store) setFollows(ctx context.Context, service string, follows []follow, whole bool) error {
	if len(follows) == 0 {
		return nil
	}
	encoded, err := json.Marshal(follows)
	if err != nil {
		return err
	}
	return s.together(ctx, func(exec execute) error {
		if _, err := exec(`INSERT INTO follows SELECT ?, value ->> 'ID', value ->> 'Title' FROM json_each(?) WHERE TRUE
			ON CONFLICT (service, id) DO UPDATE SET title = excluded.title WHERE excluded.title != ''`, service, string(encoded)); err != nil || !whole {
			return err
		}
		_, err := exec(`DELETE FROM follows WHERE service = ? AND id NOT IN (SELECT value ->> 'ID' FROM json_each(?))`, service, string(encoded))
		return err
	})
}

// originName is the title of a channel or show: the followed one's, or else that on the newest item held
// from it. There is none when it is neither.
func (s *store) originName(ctx context.Context, source, id string) (string, error) {
	follows, err := s.follows(ctx, source)
	if err != nil {
		return "", err
	}
	for _, f := range follows {
		if f.ID == id {
			return f.Title, nil
		}
	}
	title := ""
	err = s.db.QueryRowContext(ctx, `SELECT section FROM items WHERE source = ? AND `+itsOrigin+` = ? ORDER BY at DESC LIMIT 1`, source, id).Scan(&title)
	return cmp.Or(title, "Untitled"), err
}

// before is the last day before a time with anything from a channel or show, or false when there is none.
func (s *store) before(ctx context.Context, source, id string, from time.Time) (time.Time, bool, error) {
	var at int64
	err := s.db.QueryRowContext(ctx, `SELECT at FROM items WHERE source = ? AND at < ? AND `+itsOrigin+` = ? ORDER BY at DESC LIMIT 1`, source, from.Unix(), id).Scan(&at)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, false, nil
	}
	return time.Unix(at, 0), err == nil, err
}

// setChannels keeps the IDs of the channels that videos, by their addresses, are from.
func (s *store) setChannels(ctx context.Context, channels map[string]string) error {
	if len(channels) == 0 {
		return nil
	}
	encoded, err := json.Marshal(channels)
	if err != nil {
		return err
	}
	return s.exec(ctx, `INSERT INTO videos SELECT key, value FROM json_each(?) WHERE TRUE
		ON CONFLICT (url) DO UPDATE SET channel = excluded.channel WHERE channel != excluded.channel`, string(encoded))
}

// nameChannels adds the IDs of followed channels to the videos shown that aren't items, whose pages would
// otherwise have nothing on them.
func (s *store) nameChannels(ctx context.Context, groups []group) error {
	entries := map[string][]*card{}
	for _, g := range groups {
		for n := range g.Cards {
			if c := &g.Cards[n]; c.ID == 0 && c.Source == "youtube" {
				entries[c.URL] = append(entries[c.URL], c)
			}
		}
	}
	if len(entries) == 0 {
		return nil
	}
	encoded, err := json.Marshal(slices.Collect(maps.Keys(entries)))
	if err != nil {
		return err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT url, channel FROM videos WHERE url IN (SELECT value FROM json_each(?)) AND channel IN (SELECT id FROM follows)`, string(encoded))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var url, channel string
		if err := rows.Scan(&url, &channel); err != nil {
			return err
		}
		for _, c := range entries[url] {
			c.Channel = channel
		}
	}
	return rows.Err()
}

// channel is the ID of the channel whose YouTube feed the entry is from, or "".
func (e feedEntry) channel() string {
	if channel, ok := strings.CutPrefix(e.Feed.FeedURL, channelFeed); ok {
		return channel
	}
	return ""
}

// readChannels takes in the channels Miniflux has feeds of. The videos held from before their channels
// were kept get theirs from their entries, once, and any with no entry left from the one channel with
// the title they were stored with.
func (a *app) readChannels(ctx context.Context) error {
	var feeds []struct {
		FeedURL string `json:"feed_url"`
		Title   string
	}
	if err := a.miniflux.call(ctx, http.MethodGet, "/feeds", nil, &feeds); err != nil {
		return err
	}
	var channels []follow
	for _, f := range feeds {
		if channel, ok := strings.CutPrefix(f.FeedURL, channelFeed); ok && channel != "" {
			channels = append(channels, follow{channel, f.Title})
		}
	}
	if err := a.store.setFollows(ctx, "miniflux", channels, true); err != nil {
		return err
	}
	if err := a.readOldEntries(ctx); err != nil {
		return err
	}
	return a.store.exec(ctx, `INSERT OR IGNORE INTO videos SELECT url, channel FROM items
		JOIN (SELECT title AS name, MIN(id) AS channel FROM follows WHERE service != 'podcast' GROUP BY title HAVING COUNT(DISTINCT id) = 1) ON name = section
		WHERE source = 'youtube'`)
}

// readOldEntries goes over the entries that were read before their channels were kept.
func (a *app) readOldEntries(ctx context.Context) error {
	const done = "done"
	for {
		last, err := a.store.setting(ctx, "miniflux-channels")
		if err != nil || last == done {
			return err
		}
		read, err := a.store.setting(ctx, "miniflux-entry")
		if err != nil {
			return err
		}
		var entries []feedEntry
		if read != "" {
			if entries, err = a.miniflux.entries(ctx, "order=id&direction=asc&limit=200&after_entry_id="+cmp.Or(last, "0")); err != nil {
				return err
			}
		}
		channels := map[string]string{}
		last = done
		for _, e := range entries {
			last = itoa(e.ID)
			if channel := e.channel(); channel != "" {
				channels[e.URL] = channel
			}
		}
		if err := cmp.Or(a.store.setChannels(ctx, channels), a.store.setSetting(ctx, "miniflux-channels", last)); err != nil {
			return err
		}
	}
}
