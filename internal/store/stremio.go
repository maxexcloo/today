package store

import (
	"context"
	"time"
)

// The kinds of Stremio's items.
const (
	StremioEpisode = "episode"
	StremioMovie   = "movie"
	StremioSeries  = "series"
)

// isDated leaves out the shows and films from Stremio's library, which are for Queue and came out on no day.
const isDated = `id NOT IN (SELECT item_id FROM stremio WHERE kind != 'episode')`

// Title is an episode, show or film in Stremio. A name, section, picture or time that is missing is left as it is.
type Title struct {
	ID      string // In Stremio, such as tt1234567, or tt1234567:1:2 for an episode.
	Kind    string
	Name    string
	URL     string // Its own page, which stays the same whichever episode is next.
	Section string // An episode's show, or what else it is.
	Picture string
	Resume  string    // Where a show goes on from, or "".
	At      time.Time // When it came out, or was last watched or changed.
	Queued  bool      // Whether a show or film is in progress, or in the library and unwatched.
}

// stored is the ID the title is stored under.
func (t Title) stored() string { return t.Kind + ":" + t.ID }

func saveTitle(exec execute, t Title) error {
	at := t.At
	if at.IsZero() {
		at = time.Now()
	}
	if _, err := exec(`INSERT INTO items (source, external_id, title, url, discussion_url, section, points, comments, picture, at)
		VALUES ('stremio', ?1, IIF(?2 = '', 'Untitled', ?2), ?3, '', ?4, 0, 0, ?5, ?6)
		ON CONFLICT (source, external_id) DO UPDATE SET title = IIF(?2 = '', title, ?2), url = excluded.url,
		section = IIF(?4 = '', section, ?4), picture = IIF(?5 = '', picture, ?5), at = IIF(?7, excluded.at, at)`,
		t.stored(), t.Name, t.URL, t.Section, t.Picture, at.Unix(), !t.At.IsZero()); err != nil {
		return err
	}
	_, err := exec(`INSERT INTO stremio (item_id, kind, queued, resume) SELECT id, ?2, ?3, ?4 FROM items WHERE source = 'stremio' AND external_id = ?1
		ON CONFLICT (item_id) DO UPDATE SET queued = excluded.queued, resume = excluded.resume`, t.stored(), t.Kind, t.Queued, t.Resume)
	return err
}

// SaveEpisodes adds episodes on TV, or refreshes ones already held, but for what the reader did with them.
func (s *Store) SaveEpisodes(ctx context.Context, episodes []Title) error {
	if len(episodes) == 0 {
		return nil
	}
	return s.together(ctx, func(exec execute) error {
		for _, t := range episodes {
			if err := saveTitle(exec, t); err != nil {
				return err
			}
		}
		return nil
	})
}

// SaveLibrary does the same for the queued shows and films of Stremio's library, and takes the others given out of
// Queue. When whole, they are all of it, so any that is missing leaves Queue too.
func (s *Store) SaveLibrary(ctx context.Context, titles []Title, whole bool) error {
	if len(titles) == 0 {
		return nil
	}
	return s.together(ctx, func(exec execute) error {
		var queued, others []string
		for _, t := range titles {
			if !t.Queued {
				others = append(others, t.stored())
				continue
			}
			queued = append(queued, t.stored())
			if err := saveTitle(exec, t); err != nil {
				return err
			}
		}
		held, err := array(queued)
		if err != nil {
			return err
		}
		left, err := array(others)
		if err != nil {
			return err
		}
		_, err = exec(`UPDATE stremio SET queued = 0, resume = '' WHERE queued = 1 AND item_id IN (SELECT id FROM items WHERE source = 'stremio'
			AND IIF(?1, external_id NOT IN (SELECT value FROM json_each(?2)), external_id IN (SELECT value FROM json_each(?3))))`, whole, held, left)
		return err
	})
}

// Watchlist is what is in progress in Stremio, or in its library and unwatched, the last watched or added first.
func (s *Store) Watchlist(ctx context.Context) ([]Item, error) {
	return s.items(ctx, `source = 'stremio' AND id IN (SELECT item_id FROM stremio WHERE queued = 1)`)
}
