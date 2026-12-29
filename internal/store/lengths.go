package store

import (
	"context"
	"encoding/json"
)

// VideosWithoutLength are the addresses of videos, as items or in playlists, whose lengths were never asked for, the
// newest first.
func (s *Store) VideosWithoutLength(ctx context.Context, limit int) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT url FROM (SELECT url, at FROM items WHERE source = 'youtube'
		UNION ALL SELECT url, at FROM entries JOIN lists ON lists.id = list_id WHERE service = 'youtube')
		WHERE url NOT IN (SELECT url FROM video_lengths) GROUP BY url ORDER BY MAX(at) DESC, url LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var addresses []string
	for rows.Next() {
		var address string
		if err := rows.Scan(&address); err != nil {
			return nil, err
		}
		addresses = append(addresses, address)
	}
	return addresses, rows.Err()
}

// SetVideoLengths keeps how long videos are in seconds, by their addresses, or 0 for those without a length.
func (s *Store) SetVideoLengths(ctx context.Context, lengths map[string]int) error {
	if len(lengths) == 0 {
		return nil
	}
	encoded, err := json.Marshal(lengths)
	if err != nil {
		return err
	}
	return s.exec(ctx, `INSERT INTO video_lengths SELECT key, value FROM json_each(?) WHERE TRUE
		ON CONFLICT (url) DO UPDATE SET length = excluded.length`, string(encoded))
}
