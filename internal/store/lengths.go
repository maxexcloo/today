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

// byLength numbers a source's items from the shortest, with unknown lengths last. It always has the item at ?4, even
// one that was read or left the progress since, so that a page goes on from the same place.
func byLength(progress string) string {
	return `WITH ranked AS (SELECT id, ROW_NUMBER() OVER (ORDER BY length = 0, length, at DESC, id DESC) AS place
		FROM (SELECT id, at, ` + itsLength + ` AS length FROM items
		WHERE ` + from + ` AND ` + isDated + ` AND (id = ?4 OR NOT (?3 AND ` + isSeen + `) AND ` + progresses[progress] + `))) `
}

// Shortest are a source's items, or only those of an origin, with a progress or unread, the shortest first. They start
// after the item with an ID, or from the first when after is 0 or isn't there.
func (s *Store) Shortest(ctx context.Context, source, origin, progress string, unread bool, after int64, limit int) ([]Item, error) {
	ids, err := s.ids(ctx, byLength(progress)+`SELECT id FROM ranked WHERE place > IFNULL((SELECT place FROM ranked WHERE id = ?4), 0) ORDER BY place LIMIT ?5`,
		source, origin, unread, after, limit)
	if err != nil {
		return nil, err
	}
	var items []Item
	for _, id := range ids {
		items = append(items, Item{ID: id})
	}
	return s.Whole(ctx, items)
}

// ShortestPage is the item that the page with another starts after, or 0 for the first page.
func (s *Store) ShortestPage(ctx context.Context, source, origin, progress string, unread bool, id int64, size int) (int64, error) {
	ids, err := s.ids(ctx, byLength(progress)+`SELECT id FROM ranked WHERE place = (SELECT place - 1 - (place - 1) % ?5 FROM ranked WHERE id = ?4)`,
		source, origin, unread, id, size)
	if err != nil || len(ids) == 0 {
		return 0, err
	}
	return ids[0], nil
}
