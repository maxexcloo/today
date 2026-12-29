package store

import (
	"context"
	"strings"
	"time"
)

// The kinds of Stremio's items.
const (
	StremioEpisode = "episode"
	StremioMovie   = "movie"
	StremioSeries  = "series"
)

// StremioWatching is the section of a show or film in progress.
const StremioWatching = "Watching"

// EpisodesNewFor is how long an episode in Stremio is new.
const EpisodesNewFor = 30 * 24 * time.Hour

// The groups Stremio's items are in, as their pages are named.
const (
	StremioContinue = "continue-watching"
	StremioNew      = "new-episodes"
	StremioUpcoming = "upcoming"
	StremioShows    = "shows"
	StremioFilms    = "films"
)

// isDated leaves out the shows and films from Stremio's library, which came out on no day, and an episode whose date
// was put off, until it is out again.
const isDated = `id NOT IN (SELECT item_id FROM stremio WHERE kind != 'episode')
	AND NOT (source = 'stremio' AND external_id IN (SELECT id FROM stremio_upcoming WHERE at > unixepoch()))`

// isKept are the shows and films in the library.
const isKept = `(SELECT item_id FROM stremio_library WHERE kept = 1)`

// upcoming are what isn't out yet of the shows and films still in the library.
const upcoming = `stremio_upcoming WHERE at > unixepoch() AND kept_id IN (SELECT external_id FROM items WHERE source = 'stremio' AND id IN ` + isKept + `)`

// stremioGroups are the conditions for each group but Upcoming, which holds no items.
var stremioGroups = map[string]string{
	StremioContinue: `source = 'stremio' AND section = '` + StremioWatching + `' AND id IN (SELECT item_id FROM stremio WHERE queued = 1)`,
	StremioFilms:    `source = 'stremio' AND external_id LIKE 'movie:%' AND id IN ` + isKept,
	StremioNew:      `source = 'stremio' AND at <= unixepoch() AND at > unixepoch() - ` + itoa(int64(EpisodesNewFor/time.Second)) + ` AND ` + isDated,
	StremioShows:    `source = 'stremio' AND external_id LIKE 'series:%' AND id IN ` + isKept,
}

// Title is an episode, show or film in Stremio. A name, section, picture or time that is missing is left as it is.
type Title struct {
	ID       string // In Stremio, such as tt1234567, or tt1234567:1:2 for an episode.
	Kind     string
	Name     string
	URL      string // Its own page, which stays the same whichever episode is next.
	Section  string // An episode's show, or what else it is.
	Picture  string
	Resume   string    // Where a show goes on from, or "".
	Position int       // How far the reader is in a film or that episode, in seconds.
	Length   int       // How long that is, or 0 when it isn't known or wasn't started.
	At       time.Time // When it came out, or was last watched or changed.
	Queued   bool      // Whether a show or film is in progress, or in the library and unwatched.
	Kept     bool      // Whether a show or film is in the library.
	Watched  bool      // Whether a show or film was watched. SetWatched says so of episodes.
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

// saveEpisode does that for one that is out.
func saveEpisode(exec execute, t Title) error {
	if err := saveTitle(exec, t); err != nil {
		return err
	}
	_, err := exec(`DELETE FROM stremio_upcoming WHERE id = ?`, t.stored())
	return err
}

// SaveEpisodes adds episodes on TV, or refreshes ones already held, but for what the reader did with them.
func (s *Store) SaveEpisodes(ctx context.Context, episodes []Title) error {
	if len(episodes) == 0 {
		return nil
	}
	return s.together(ctx, func(exec execute) error {
		for _, t := range episodes {
			if err := saveEpisode(exec, t); err != nil {
				return err
			}
		}
		return nil
	})
}

// SaveLibrary does the same for the shows and films in Stremio's library or in progress there, and takes the others
// given out of both and Queue. When whole, they are all of it, so any that is missing leaves too.
func (s *Store) SaveLibrary(ctx context.Context, titles []Title, whole bool) error {
	if len(titles) == 0 {
		return nil
	}
	return s.together(ctx, func(exec execute) error {
		var saved, others []string
		for _, t := range titles {
			if !t.Queued && !t.Kept {
				others = append(others, t.stored())
				continue
			}
			saved = append(saved, t.stored())
			if err := saveTitle(exec, t); err != nil {
				return err
			}
			if _, err := exec(`INSERT INTO stremio_library (item_id, kept, watched) SELECT id, ?2, ?3 FROM items WHERE source = 'stremio' AND external_id = ?1
				ON CONFLICT (item_id) DO UPDATE SET kept = excluded.kept, watched = excluded.watched`, t.stored(), t.Kept, t.Watched); err != nil {
				return err
			}
			if _, err := exec(`INSERT INTO stremio_progress (item_id, position, length) SELECT id, ?2, ?3 FROM items WHERE source = 'stremio' AND external_id = ?1
				ON CONFLICT (item_id) DO UPDATE SET position = excluded.position, length = excluded.length`, t.stored(), t.Position, t.Length); err != nil {
				return err
			}
		}
		held, err := array(saved)
		if err != nil {
			return err
		}
		left, err := array(others)
		if err != nil {
			return err
		}
		const gone = ` AND item_id IN (SELECT id FROM items WHERE source = 'stremio'
			AND IIF(?1, external_id NOT IN (SELECT value FROM json_each(?2)), external_id IN (SELECT value FROM json_each(?3))))`
		for _, statement := range []string{`UPDATE stremio SET queued = 0, resume = '' WHERE queued = 1`, `UPDATE stremio_library SET kept = 0 WHERE kept = 1`, `DELETE FROM stremio_progress WHERE TRUE`} {
			if _, err := exec(statement+gone, whole, held, left); err != nil {
				return err
			}
		}
		return nil
	})
}

// Upcoming is what isn't out yet of a show, or a film, soonest first.
type Upcoming struct {
	Of     Title // The show or film in the library.
	Titles []Title
	Whole  bool // Whether that is all there is, so that any other of it is gone.
}

// SaveUpcoming keeps those, apart from the items.
func (s *Store) SaveUpcoming(ctx context.Context, found []Upcoming) error {
	if len(found) == 0 {
		return nil
	}
	return s.together(ctx, func(exec execute) error {
		for _, u := range found {
			if u.Whole {
				if _, err := exec(`DELETE FROM stremio_upcoming WHERE kept_id = ?`, u.Of.stored()); err != nil {
					return err
				}
			}
			for _, t := range u.Titles {
				if _, err := exec(`INSERT INTO stremio_upcoming (id, kept_id, title, url, section, picture, at) VALUES (?, ?, ?, ?, ?, ?, ?)
					ON CONFLICT (id) DO UPDATE SET title = excluded.title, url = excluded.url, section = excluded.section, picture = excluded.picture, at = excluded.at`,
					t.stored(), u.Of.stored(), t.Name, t.URL, t.Section, t.Picture, t.At.Unix()); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// ReleaseEpisodes adds the episodes that came out since they were kept as upcoming, without waiting for their show to
// be read again. One already held keeps what the reader did with it.
func (s *Store) ReleaseEpisodes(ctx context.Context) error {
	due, err := s.upcoming(ctx, `stremio_upcoming WHERE at <= unixepoch() AND id LIKE 'episode:%'
		AND kept_id IN (SELECT external_id FROM items WHERE source = 'stremio' AND id IN `+isKept+`)`)
	if err != nil {
		return err
	}
	var episodes []Title
	for _, i := range due {
		episodes = append(episodes, Title{ID: strings.TrimPrefix(i.ExternalID, StremioEpisode+":"), Kind: StremioEpisode, Name: i.Title, URL: i.URL, Section: i.Section, Picture: i.Picture, At: i.At})
	}
	return s.SaveEpisodes(ctx, episodes)
}

// SetWatched keeps which episodes were watched in Stremio, out of all that is known of, by their IDs there.
func (s *Store) SetWatched(ctx context.Context, known, watched []string) error {
	if len(known) == 0 {
		return nil
	}
	all, err := array(known)
	if err != nil {
		return err
	}
	seen, err := array(watched)
	if err != nil {
		return err
	}
	return s.exec(ctx, `INSERT INTO stremio_library (item_id, kept, watched)
		SELECT id, 0, external_id IN (SELECT 'episode:' || value FROM json_each(?2)) FROM items
		WHERE source = 'stremio' AND external_id IN (SELECT 'episode:' || value FROM json_each(?1))
		ON CONFLICT (item_id) DO UPDATE SET watched = excluded.watched WHERE watched != excluded.watched`, all, seen)
}

// StremioGroup is what is in one of Stremio's groups, the newest or last watched first, or for Upcoming the soonest.
// What is upcoming has no ID, as it isn't an item.
func (s *Store) StremioGroup(ctx context.Context, name string) ([]Item, error) {
	if name == StremioUpcoming {
		return s.upcoming(ctx, upcoming)
	}
	return s.items(ctx, stremioGroups[name])
}

// StremioCounts are how many are in each group.
func (s *Store) StremioCounts(ctx context.Context) (map[string]int, error) {
	counts := map[string]int{}
	count := func(name, what string) error {
		var n int
		err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+what).Scan(&n)
		counts[name] = n
		return err
	}
	for name, where := range stremioGroups {
		if err := count(name, `items WHERE `+where); err != nil {
			return nil, err
		}
	}
	return counts, count(StremioUpcoming, upcoming)
}

func (s *Store) upcoming(ctx context.Context, from string) ([]Item, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, title, url, section, picture, at, kept_id FROM `+from+` ORDER BY at, section, LENGTH(id), id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []Item
	for rows.Next() {
		i := Item{Source: "stremio"}
		var at int64
		if err := rows.Scan(&i.ExternalID, &i.Title, &i.URL, &i.Section, &i.Picture, &at, &i.Show); err != nil {
			return nil, err
		}
		i.At = time.Unix(at, 0)
		items = append(items, i)
	}
	return items, rows.Err()
}

// Watchlist is what is in progress in Stremio, or in its library and unwatched, the last watched or added first.
func (s *Store) Watchlist(ctx context.Context) ([]Item, error) {
	return s.items(ctx, `source = 'stremio' AND id IN (SELECT item_id FROM stremio WHERE queued = 1)`)
}
