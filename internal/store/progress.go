package store

import "context"

// How far the reader is in an episode, a book, or a show or film in Stremio, as pages can be filtered.
const (
	Started   = "started"
	Unstarted = "unstarted"
	Unwatched = "unwatched"
	Watched   = "watched"
)

const (
	isBook = `source = 'book' AND id IN (SELECT item_id FROM books WHERE `

	// isGoing is a book being read, or one that was begun and neither finished nor given up.
	isGoing = `(status IN ('reading', 'rereading') OR progress > 0 AND status IN ('', 'on_hold', 'unread', '` + WantToRead + `'))`

	isWatched = `id IN (SELECT item_id FROM stremio_library WHERE watched = 1)`
)

// progresses are the conditions for each, and for "", which is everything. An episode archived in Pocket Casts is
// neither started nor to be.
var progresses = map[string]string{
	"": `TRUE`,
	Started: `(` + inProgress + ` OR ` + isBook + isGoing + `)
		OR source = 'stremio' AND section = '` + StremioWatching + `')`,
	Unstarted: `(` + isUnfinished + ` AND NOT ` + inProgress + ` OR ` + isBook + `status IN ('', 'unread', '` + WantToRead + `') AND progress = 0)
		OR source = 'stremio' AND section != '` + StremioWatching + `' AND NOT ` + isWatched + `)`,
	Unwatched: `(source = 'stremio' AND NOT ` + isWatched + `)`,
	Watched:   `(source = 'stremio' AND ` + isWatched + `)`,
}

// Progressing are the IDs of the items with a progress.
func (s *Store) Progressing(ctx context.Context, progress string) (map[int64]bool, error) {
	ids, err := s.ids(ctx, `SELECT id FROM items WHERE `+progresses[progress])
	found := map[int64]bool{}
	for _, id := range ids {
		found[id] = true
	}
	return found, err
}

// ids are what a query gives.
func (s *Store) ids(ctx context.Context, query string, args ...any) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
