package store

import "context"

// Adopt gives a video that a playlist held first its entry's ID in Miniflux.
func (s *Store) Adopt(ctx context.Context, video, entry string) error {
	return s.exec(ctx, `UPDATE OR IGNORE items SET external_id = ? WHERE source = 'youtube' AND external_id = ?`, entry, PlaylistVideo+video)
}

// FeedItems are the IDs of the items for Miniflux's entries, by those entries' IDs.
func (s *Store) FeedItems(ctx context.Context, entries []string) (map[string]int64, error) {
	return s.itemsOf(ctx, isEntry, entries)
}

// itemsOf are the IDs of the items with any of a service's IDs, by those.
func (s *Store) itemsOf(ctx context.Context, where string, externals []string) (map[string]int64, error) {
	encoded, err := array(externals)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT external_id, id FROM items WHERE `+where+` AND external_id IN (SELECT value FROM json_each(?))`, encoded)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := map[string]int64{}
	for rows.Next() {
		var external string
		var id int64
		if err := rows.Scan(&external, &id); err != nil {
			return nil, err
		}
		ids[external] = id
	}
	return ids, rows.Err()
}
