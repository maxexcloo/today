package store

import (
	"context"
	"time"
)

const inPodcasts = `(SELECT url FROM ` + held + ` JOIN lists ON lists.id = list_id WHERE service = 'podcast')`

// Episode is what is known of a podcast's episode. What is missing is left as it is.
type Episode struct {
	ID        string // At Pocket Casts.
	Title     string
	Show      string // Its ID.
	ShowTitle string
	At        time.Time
	Length    int64 // In seconds, or 0.
	Audio     string
	Position  int64 // How far the reader is, in seconds.
	Placed    bool  // Whether the position is known.
	Asked     bool  // Whether its own state was just asked for, so that its length isn't missing for want of that.
}

// KeepEpisode stores an episode, or adds to what is known of one. One whose length isn't known yet is
// asked about later, unless it just was.
func (s *Store) KeepEpisode(ctx context.Context, e Episode) error {
	at, asked := e.At, time.Now().Unix()
	if at.IsZero() {
		at = time.Now()
	}
	if e.Length == 0 && !e.Asked {
		asked = 0
	}
	return s.together(ctx, func(exec execute) error {
		if _, err := exec(`INSERT INTO items (source, external_id, title, url, discussion_url, section, points, comments, picture, at) VALUES ('podcast', ?, ?, ?, '', ?, 0, 0, '', ?)
			ON CONFLICT (source, external_id) DO UPDATE SET title = CASE excluded.title WHEN '' THEN title ELSE excluded.title END,
			section = CASE excluded.section WHEN '' THEN section ELSE excluded.section END`, e.ID, e.Title, EpisodeURL+e.ID, e.ShowTitle, at.Unix()); err != nil {
			return err
		}
		_, err := exec(`INSERT INTO episodes (item_id, show, length, position, audio, asked) SELECT id, ?2, ?3, ?4, ?5, ?6 FROM items WHERE source = 'podcast' AND external_id = ?1
			ON CONFLICT (item_id) DO UPDATE SET show = CASE excluded.show WHEN '' THEN show ELSE excluded.show END,
			length = CASE excluded.length WHEN 0 THEN length ELSE excluded.length END,
			position = CASE WHEN ?7 THEN excluded.position ELSE position END,
			audio = CASE excluded.audio WHEN '' THEN audio ELSE excluded.audio END`,
			e.ID, e.Show, e.Length, e.Position, e.Audio, asked, e.Placed)
		return err
	})
}

// EpisodeItems are the IDs of the items for the episodes held, by their IDs at Pocket Casts.
func (s *Store) EpisodeItems(ctx context.Context, episodes []string) (map[string]int64, error) {
	return s.itemsOf(ctx, isPodcast, episodes)
}

// ShowTitles are those of the shows with episodes here, by their IDs.
func (s *Store) ShowTitles(ctx context.Context) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT show, section FROM episodes JOIN items ON id = item_id WHERE section != ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	shows := map[string]string{}
	for rows.Next() {
		var show, title string
		if err := rows.Scan(&show, &title); err != nil {
			return nil, err
		}
		shows[show] = title
	}
	return shows, rows.Err()
}

// Playback is where an episode's audio is and how far the reader is in it, in seconds.
func (s *Store) Playback(ctx context.Context, id int64) (audio string, position int64, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT audio, position FROM episodes WHERE item_id = ?`, id).Scan(&audio, &position)
	return audio, position, err
}

// AskSoon has the episodes' own states asked for with the next, unless that was done lately.
func (s *Store) AskSoon(ctx context.Context, unless time.Duration, ids []int64) error {
	encoded, err := array(ids)
	if err != nil {
		return err
	}
	return s.exec(ctx, `UPDATE episodes SET asked = 0 WHERE asked <= ? AND item_id IN (SELECT value FROM json_each(?))`, time.Now().Add(-unless).Unix(), encoded)
}

// Asked keeps that an episode's own state was just asked for.
func (s *Store) Asked(ctx context.Context, id int64) error {
	return s.exec(ctx, `UPDATE episodes SET asked = ? WHERE item_id = ?`, time.Now().Unix(), id)
}

// ToAsk are the episodes whose turn it is to have their own states asked for: those not asked about within
// every, when they were published within the last while or are in Queue.
func (s *Store) ToAsk(ctx context.Context, every, last time.Duration, limit int) ([]Item, error) {
	return s.items(ctx, `id IN (SELECT id FROM items JOIN episodes ON item_id = id WHERE source = 'podcast'
		AND (asked = 0 OR asked < ? AND (at > ? OR watch = 'later' OR url IN `+inPodcasts+`)) ORDER BY asked, at DESC LIMIT ?)`,
		time.Now().Add(-every).Unix(), time.Now().Add(-last).Unix(), limit)
}

// SetFresh keeps which episodes are the new ones. One no longer among them may have been played, so its own
// state is asked for.
func (s *Store) SetFresh(ctx context.Context, ids []int64) error {
	encoded, err := array(ids)
	if err != nil {
		return err
	}
	return s.together(ctx, func(exec execute) error {
		if _, err := exec(`UPDATE episodes SET fresh = 0, asked = 0 WHERE fresh = 1 AND item_id NOT IN (SELECT value FROM json_each(?))`, encoded); err != nil {
			return err
		}
		_, err := exec(`UPDATE episodes SET fresh = 1 WHERE item_id IN (SELECT value FROM json_each(?))`, encoded)
		return err
	})
}

// AddsToUpNext is whether an episode is still to be added to Up Next.
func (s *Store) AddsToUpNext(ctx context.Context) (bool, error) {
	return s.is(ctx, `SELECT EXISTS (SELECT 1 FROM unsent JOIN items ON id = item_id WHERE kind = 'upnext' AND watch = 'later')`)
}
