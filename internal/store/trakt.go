package store

import (
	"context"
	"strconv"
	"time"
)

// The kinds of Trakt's items.
const (
	TraktEpisode = "episode"
	TraktMovie   = "movie"
	TraktShow    = "show"
)

// TraktSite starts the address of a page there, which an item has only while it can't open in Stremio.
const TraktSite = "https://trakt.tv/"

// isDated leaves out the shows and films only on Trakt's watchlist, which are for Queue and came out on no day.
const isDated = `id NOT IN (SELECT item_id FROM trakt WHERE kind != 'episode')`

// Title is an episode, show or film at Trakt. A name, section or time that is missing is left as it is.
type Title struct {
	ID      int64 // At Trakt, where each kind has its own.
	Name    string
	URL     string
	Section string    // An episode's show, or what else it is.
	At      time.Time // When it aired or was added to the watchlist.
}

// traktID is the ID a kind's title is stored under.
func traktID(kind string, id int64) string {
	if kind == TraktEpisode {
		kind = "ep"
	}
	return kind + ":" + strconv.FormatInt(id, 10)
}

// SaveEpisodes adds episodes on TV, or refreshes ones already held, but for what the reader did with them.
func (s *Store) SaveEpisodes(ctx context.Context, episodes []Title) error {
	return s.saveTrakt(ctx, TraktEpisode, episodes, false)
}

// SaveWatchlist does the same for the shows or films on Trakt's watchlist. When whole, they are all of that kind,
// so any other has left it.
func (s *Store) SaveWatchlist(ctx context.Context, kind string, titles []Title, whole bool) error {
	return s.saveTrakt(ctx, kind, titles, whole)
}

func (s *Store) saveTrakt(ctx context.Context, kind string, titles []Title, whole bool) error {
	if len(titles) == 0 {
		return nil
	}
	return s.together(ctx, func(exec execute) error {
		var ids []string
		for _, t := range titles {
			id, at := traktID(kind, t.ID), t.At
			ids = append(ids, id)
			if at.IsZero() {
				at = time.Now()
			}
			// Lists and bookmarks go by the address, so one in Stremio isn't given up when an answer lacks its ID.
			if _, err := exec(`INSERT INTO items (source, external_id, title, url, discussion_url, section, points, comments, picture, at)
				VALUES ('trakt', ?1, IIF(?2 = '', 'Untitled', ?2), ?3, '', ?4, 0, 0, '', ?5)
				ON CONFLICT (source, external_id) DO UPDATE SET title = IIF(?2 = '', title, ?2),
				url = IIF(SUBSTR(?3, 1, LENGTH(?7)) = ?7, IIF(SUBSTR(url, 1, LENGTH(?7)) = ?7, ?3, url), ?3),
				section = IIF(?4 = '', section, ?4), at = IIF(?6, excluded.at, at)`,
				id, t.Name, t.URL, t.Section, at.Unix(), !t.At.IsZero(), TraktSite); err != nil {
				return err
			}
			if _, err := exec(`INSERT INTO trakt (item_id, kind, watchlist) SELECT id, ?2, ?3 FROM items WHERE source = 'trakt' AND external_id = ?1
				ON CONFLICT (item_id) DO UPDATE SET watchlist = excluded.watchlist`, id, kind, kind != TraktEpisode); err != nil {
				return err
			}
		}
		if !whole {
			return nil
		}
		held, err := array(ids)
		if err != nil {
			return err
		}
		_, err = exec(`UPDATE trakt SET watchlist = 0 WHERE kind = ? AND watchlist = 1
			AND item_id NOT IN (SELECT id FROM items WHERE source = 'trakt' AND external_id IN (SELECT value FROM json_each(?)))`, kind, held)
		return err
	})
}

// Watchlist is what is on Trakt's watchlist, the last added first.
func (s *Store) Watchlist(ctx context.Context) ([]Item, error) {
	return s.items(ctx, `source = 'trakt' AND id IN (SELECT item_id FROM trakt WHERE watchlist = 1)`)
}
