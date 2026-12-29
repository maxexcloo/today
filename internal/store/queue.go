package store

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"
)

// inQueue are the videos in the Today playlist as the reader last left it, without those on their way to a playlist.
const inQueue = `watch = 'later' AND source != 'podcast' AND url NOT IN (SELECT url FROM moves WHERE list_id = 0)`

const (
	// isUnfinished are the episodes neither played nor, as far as Pocket Casts has said, archived there.
	isUnfinished = isPodcast + ` AND watch != 'watched' AND id NOT IN (SELECT item_id FROM synced WHERE kind = 'archived' AND value = 1)`
	isStarted    = `id IN (SELECT item_id FROM synced WHERE kind = 'progress' AND value = 1)` // There.

	inProgress = `(` + isUnfinished + ` AND (` + isStarted + ` OR id IN (SELECT item_id FROM episodes WHERE position > 0)))`
	isUnplayed = `(` + isUnfinished + ` AND (watch = 'later' OR ` + isStarted + ` OR id IN (SELECT item_id FROM episodes WHERE fresh = 1)))`
)

// Newest sorts videos by when they were published.
func Newest(items []Item) {
	slices.SortStableFunc(items, func(x, y Item) int { return y.At.Compare(x.At) })
}

// eachVideo keeps one item for each video: a video from YouTube over a story linking to it, and
// then one that Queue was pressed on.
func eachVideo(items []Item) []Item {
	rank := func(i Item) int {
		n := 0
		if i.Source != "youtube" {
			n = 2
		}
		if i.Watch != "later" {
			n++
		}
		return n
	}
	slices.SortStableFunc(items, func(x, y Item) int { return cmp.Compare(rank(x), rank(y)) })
	seen := map[string]bool{}
	return slices.DeleteFunc(items, func(i Item) bool {
		again := seen[i.Video()]
		seen[i.Video()] = true
		return again
	})
}

// OwnQueue is what is in the Today playlist, the newest first.
func (s *Store) OwnQueue(ctx context.Context) ([]Item, error) {
	items, err := s.items(ctx, inQueue)
	items = eachVideo(items)
	Newest(items)
	return items, err
}

// UpNext is what is in Up Next, the newest first.
func (s *Store) UpNext(ctx context.Context) ([]Item, error) {
	return s.items(ctx, `source = 'podcast' AND watch = 'later'`)
}

// InProgress are the episodes started here or in Pocket Casts and not finished, the newest first.
func (s *Store) InProgress(ctx context.Context) ([]Item, error) { return s.items(ctx, inProgress) }

// Unplayed are the new episodes, those in progress in Pocket Casts and those in Up Next that aren't played, the
// newest first.
func (s *Store) Unplayed(ctx context.Context) ([]Item, error) { return s.items(ctx, isUnplayed) }

// keptApart are the IDs of a service's playlists whose names are to be kept apart from the rest of Queue, as
// JSON.
func (s *Store) keptApart(ctx context.Context, service string) (string, error) {
	p, err := s.Preferences(ctx)
	if err != nil {
		return "", err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, title FROM lists WHERE service = ?`, service)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var apart []int64
	for rows.Next() {
		var id int64
		var title string
		if err := rows.Scan(&id, &title); err != nil {
			return "", err
		}
		if slices.ContainsFunc(p.KeptApart, func(name string) bool { return strings.EqualFold(name, strings.TrimSpace(title)) }) {
			apart = append(apart, id)
		}
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	return array(apart)
}

// inPlaylists are the addresses in a service's playlists, without those kept apart.
const inPlaylists = `(SELECT url FROM ` + held + ` JOIN lists ON lists.id = list_id WHERE service = ? AND list_id NOT IN (SELECT value FROM json_each(?)))`

// Watching is every video in Queue, each once and the newest first: those in the Today playlist and, when
// YouTube is connected, in the others that aren't kept apart. Those that aren't items here have no ID.
func (s *Store) Watching(ctx context.Context, connected bool) ([]Item, error) {
	if !connected {
		return s.items(ctx, "watch = 'later' AND source != 'podcast'")
	}
	apart, err := s.keptApart(ctx, "youtube")
	if err != nil {
		return nil, err
	}
	// One on its way from the Today playlist to another goes by whether that is kept apart.
	items, err := s.items(ctx, inQueue+` OR source = 'youtube' AND url IN `+inPlaylists, "youtube", apart)
	if err != nil {
		return nil, err
	}
	entries, err := s.entries(ctx, "youtube", apart, `(list_id, url) IN `+held)
	items = eachVideo(append(items, entries...))
	Newest(items)
	return items, err
}

// Listening is every episode in Queue, each once and the newest first: those in Up Next, in progress and
// unplayed and, when Pocket Casts is connected, in the playlists that aren't kept apart.
func (s *Store) Listening(ctx context.Context, connected bool) ([]Item, error) {
	const own = `watch = 'later' OR ` + inProgress + ` OR ` + isUnplayed
	if !connected {
		return s.items(ctx, isPodcast+` AND (`+own+`)`)
	}
	apart, err := s.keptApart(ctx, "podcast")
	if err != nil {
		return nil, err
	}
	items, err := s.items(ctx, isPodcast+` AND (`+own+` OR url IN `+inPlaylists+`)`, "podcast", apart)
	if err != nil {
		return nil, err
	}
	// An episode is stored as an item soon after its playlist is read.
	entries, err := s.entries(ctx, "podcast", apart, `url NOT IN (SELECT url FROM items WHERE source = 'podcast')`)
	items = append(items, entries...)
	Newest(items)
	return items, err
}

// entries are those of a service's lists, without the ones whose IDs are in apart, each address once and
// without an ID. Videos are liked, as they will be once they are items.
func (s *Store) entries(ctx context.Context, service, apart, where string) ([]Item, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT url, entries.title, section, MAX(at), IFNULL((SELECT length FROM video_lengths WHERE video_lengths.url = entries.url), 0)
		FROM entries JOIN lists ON lists.id = list_id
		WHERE service = ? AND list_id NOT IN (SELECT value FROM json_each(?)) AND `+where+` GROUP BY url`, service, apart)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []Item
	for rows.Next() {
		i := StartingAs(service)
		var at int64
		if err := rows.Scan(&i.URL, &i.Title, &i.Section, &at, &i.Length); err != nil {
			return nil, err
		}
		i.At = time.Unix(at, 0)
		items = append(items, i)
	}
	return items, rows.Err()
}

// ToQueue are the videos to add to the Today playlist and those to remove from it, without the ones YouTube
// refused. Pressing Queue again tries a refused video again.
func (s *Store) ToQueue(ctx context.Context) ([]Item, error) {
	if err := s.exec(ctx, `DELETE FROM refusals WHERE list_id = 0 AND url NOT IN (SELECT url FROM items WHERE watch = 'later')`); err != nil {
		return nil, err
	}
	return s.items(ctx, "source != 'podcast' AND (watch = 'later') != (playlist_item_id != '') AND (watch != 'later' OR url NOT IN (SELECT url FROM refusals WHERE list_id = 0))")
}

// SetPlaylistItem keeps a video's entry in the Today playlist, or "" once it is out, and that YouTube was told
// of the presses up to latest.
func (s *Store) SetPlaylistItem(ctx context.Context, id int64, entry string, latest int64) error {
	return s.together(ctx, func(exec execute) error {
		if _, err := exec(`UPDATE items SET playlist_item_id = ? WHERE id = ?`, entry, id); err != nil {
			return err
		}
		if _, err := exec(`INSERT OR REPLACE INTO synced (item_id, kind, value, sent) VALUES (?, 'later', ?, ?)`, id, entry != "", time.Now().Unix()); err != nil {
			return err
		}
		_, err := exec(`DELETE FROM unsent WHERE item_id = ? AND kind = 'later' AND number <= ?`, id, latest)
		return err
	})
}

// Requeued is whether Queue was pressed again on a video that has an entry in the Today playlist, which may
// have been removed there before that.
func (s *Store) Requeued(ctx context.Context) (bool, error) {
	return s.is(ctx, `SELECT EXISTS (SELECT 1 FROM unsent JOIN items ON id = item_id WHERE kind = 'later' AND watch = 'later' AND playlist_item_id != '')`)
}

// MaybeQueued are the items in Queue or the Today playlist, and those at the addresses just read from it.
func (s *Store) MaybeQueued(ctx context.Context, addresses []string) ([]Item, error) {
	encoded, err := array(addresses)
	if err != nil {
		return nil, err
	}
	return s.items(ctx, `playlist_item_id != '' OR watch = 'later' AND source != 'podcast' OR source = 'youtube' AND url IN (SELECT value FROM json_each(?))`, encoded)
}

// QueueUnsettled is whether YouTube was told of a video within grace, and whether it is still to be told.
func (s *Store) QueueUnsettled(ctx context.Context, id int64, grace time.Duration) (recent, pressed bool, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM synced WHERE item_id = ?1 AND kind = 'later' AND sent > ?2), EXISTS (SELECT 1 FROM unsent WHERE item_id = ?1 AND kind = 'later')`,
		id, time.Now().Add(-grace).Unix()).Scan(&recent, &pressed)
	return recent, pressed, err
}

// TakeQueued takes in a video's entry in the Today playlist and whether it is in Queue, unless the reader
// changed that since the item was read. Starring has Miniflux told when it changes.
func (s *Store) TakeQueued(ctx context.Context, i Item, watch, entry string, starring bool) error {
	return s.together(ctx, func(exec execute) error {
		moved, err := exec(`UPDATE items SET watch = ?, playlist_item_id = ? WHERE id = ? AND watch = ?`, watch, entry, i.ID, i.Watch)
		if err != nil || moved == 0 || watch == i.Watch || !starring {
			return err
		}
		_, err = exec(unsent("star", isUnlikeStar), i.ID)
		return err
	})
}

// QueueTold forgets the presses on Queue up to latest, as the Today playlist was read since.
func (s *Store) QueueTold(ctx context.Context, latest int64) error {
	return s.exec(ctx, `DELETE FROM unsent WHERE kind = 'later' AND number <= ?`, latest)
}

// LeaveQueue takes videos out of the Today playlist that are now in the one they moved to, and gives whether
// there were any. YouTube and Miniflux hear of it only then, as from a press.
func (s *Store) LeaveQueue(ctx context.Context) (bool, error) {
	const moved = `url IN (SELECT url FROM moves WHERE list_id = 0 AND (to_id, url) NOT IN (SELECT list_id, url FROM changes))`
	items, err := s.items(ctx, `watch = 'later' AND `+moved)
	if err != nil || len(items) == 0 {
		return false, err
	}
	return true, s.together(ctx, func(exec execute) error {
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
	})
}

// ToRate are the videos to ask YouTube's rating of: those at the liked addresses it isn't known to have as
// liked, the last ones it has rated and, unless from is zero, the newest since then.
func (s *Store) ToRate(ctx context.Context, liked []string, from time.Time) ([]Item, error) {
	encoded, err := array(liked)
	if err != nil {
		return nil, err
	}
	where, args := `source = 'youtube' AND (url IN (SELECT value FROM json_each(?)) AND id NOT IN (SELECT item_id FROM synced WHERE kind = 'like' AND value = 1)
		OR id IN (SELECT id FROM items JOIN synced ON item_id = id WHERE kind = 'like' AND value != 0 ORDER BY at DESC LIMIT 50)`, []any{encoded}
	if !from.IsZero() {
		where += ` OR id IN (SELECT id FROM items WHERE source = 'youtube' AND at > ? ORDER BY at DESC LIMIT 150)`
		args = append(args, from.Unix())
	}
	return s.items(ctx, where+`)`, args...)
}
