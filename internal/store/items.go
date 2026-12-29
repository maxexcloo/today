package store

import (
	"cmp"
	"context"
	"database/sql"
	"net/url"
	"slices"
	"strings"
	"time"
)

const columns = `id, source, external_id, title, url, discussion_url, section, points, comments, picture, at, rating, read, watch, playlist_item_id,
  IFNULL((SELECT score FROM scores WHERE item_id = items.id), 50),
  IFNULL(kind, ''), IFNULL(width, 0), IFNULL(height, 0), IFNULL(hls, ''), IFNULL(mp4, ''),
  COALESCE((SELECT bookmarks.at FROM bookmarks WHERE item_id = items.id AND wanted = 1), 0), ` + isListed + `,
  IFNULL((SELECT show FROM episodes WHERE episodes.item_id = items.id), ''),
  ` + itsLength + `,
  IFNULL((SELECT audio FROM episodes WHERE episodes.item_id = items.id), ''), COALESCE((SELECT position FROM episodes WHERE episodes.item_id = items.id), (SELECT position FROM stremio_progress WHERE stremio_progress.item_id = items.id), 0),
  CASE source WHEN 'youtube' THEN IFNULL((SELECT channel FROM videos WHERE videos.url = items.url), '') ELSE '' END,
  IFNULL((SELECT status FROM books WHERE books.item_id = items.id), ''), IFNULL((SELECT progress FROM books WHERE books.item_id = items.id), 0),
  source = 'hn' AND external_id IN (SELECT external_id FROM hn_homepage), IFNULL((SELECT resume FROM stremio WHERE stremio.item_id = items.id), ''),
  IFNULL((SELECT watched FROM stremio_library WHERE stremio_library.item_id = items.id), 0),
  IFNULL((SELECT text FROM flairs WHERE flairs.item_id = items.id), '')`

// itsLength is an episode's or a video's, or that of what is in progress in Stremio, in seconds, or 0 when it isn't known.
const itsLength = `COALESCE((SELECT length FROM episodes WHERE episodes.item_id = items.id), (SELECT length FROM video_lengths WHERE video_lengths.url = items.url AND source = 'youtube'),
  (SELECT length FROM stremio_progress WHERE stremio_progress.item_id = items.id), 0)`

// itsOrigin is what an item's page is named by: its subreddit, or the ID of its channel, show or library. It is
// "" when that isn't known.
const itsOrigin = `CASE source WHEN 'book' THEN IFNULL((SELECT library_id FROM book_libraries WHERE book_libraries.item_id = items.id), '')
  WHEN 'podcast' THEN IFNULL((SELECT show FROM episodes WHERE episodes.item_id = items.id), '')
  WHEN 'reddit' THEN section WHEN 'youtube' THEN IFNULL((SELECT channel FROM videos WHERE videos.url = items.url), '') ELSE '' END`

// Item is a story, post, video, episode, show, film, book or saved link.
type Item struct {
	ID            int64
	Source        string // book, feed, hn, link, podcast, reddit, stremio or youtube, or trakt from before Stremio took its place
	ExternalID    string
	Title         string
	URL           string
	DiscussionURL string
	Section       string // The subreddit, channel, feed, show, authors or a saved link's site.
	Points        int
	Comments      int
	Picture       string    // A Reddit post's picture on Redlib, a book's cover here, or a poster or still from Stremio.
	At            time.Time // When it reached the front page, was published elsewhere or was saved.
	Rating        int       // -1, 0 or 1
	Read          bool
	Watch         string // "", later or watched
	PlaylistItem  string // Its entry in the YouTube playlist.
	Score         int    // How much the reader will probably like it, from 0 to 100, or 50 when it isn't scored.
	Bookmarked    int64  // When the reader bookmarked it, in milliseconds, or 0.
	Listed        bool   // Whether a list the reader fills holds it.
	Media         Media
	Show          string // The ID of an episode's show, or for what is upcoming in Stremio of the show or film.
	Flair         string // A Reddit post's, with whether it is marked NSFW or a spoiler, or "".
	Length        int    // An episode's or a video's, or that of what is in progress in Stremio, in seconds, or 0 when it isn't known.
	Audio         string // Where an episode's audio is, as its show gave it, or "".
	Position      int    // How far the reader is in it, in seconds.
	Channel       string // The ID of a video's channel on YouTube, or "" when it isn't known.
	BookStatus    string // BookOrbit's name for a book's, such as reading, or "".
	BookProgress  int    // How far the reader is in a book, from 0 to 100.
	Homepage      bool   // Whether a story was on Hacker News's front page when it was last read.
	Resume        string // Where a show goes on from in Stremio, or "".
	Karakeep      bool   // Whether its link is in Karakeep or on its way there, which only Saved says.
	Unsorted      bool   // Whether it is there in none of the lists the reader fills, which only Saved says.
	Watched       bool   // Whether an episode, show or film was watched in Stremio.
}

// Media is what a Reddit post shows large. Its picture, or its video's still, is the item's Picture.
type Media struct {
	Kind          string // "", image or video
	Width, Height int    // 0 when Redlib doesn't say.
	HLS, MP4      string
}

const tallest = 512

// ShownWidth and ShownHeight keep the shape of media with a known size within the tallest shown.
func (m Media) ShownWidth() int { return m.Width * m.ShownHeight() / m.Height }

func (m Media) ShownHeight() int { return min(m.Height, tallest) }

// Queues is whether the item can go in Queue.
func (i Item) Queues() bool { return i.Source == "podcast" || i.Video() != "" }

// Video is the YouTube video an item links to, if it does.
func (i Item) Video() string {
	link, err := url.Parse(i.URL)
	if err != nil {
		return ""
	}
	switch strings.TrimPrefix(strings.TrimPrefix(link.Hostname(), "www."), "m.") {
	case "youtu.be":
		return strings.Trim(link.Path, "/")
	case "youtube.com":
		if short, ok := strings.CutPrefix(link.Path, "/shorts/"); ok {
			return short
		}
		return link.Query().Get("v")
	}
	return ""
}

// Seen is whether the item counts as read: it is, or it is an episode that was played, or was watched in Stremio.
func (i Item) Seen() bool {
	return i.Read || i.Watched || i.Source == "podcast" && i.Watch == "watched"
}

// isSeen is the same.
const isSeen = `(read = 1 OR ` + isPodcast + ` AND watch = 'watched' OR id IN (SELECT item_id FROM stremio_library WHERE watched = 1))`

// Shelf is the service whose lists can hold the item.
func (i Item) Shelf() string {
	if i.Source == "podcast" || i.Source == "youtube" {
		return i.Source
	}
	return "karakeep"
}

// Thread is the ID of the Hacker News thread that a story has, or that a saved link is, or "".
func (i Item) Thread() string {
	switch i.Source {
	case "hn":
		return i.ExternalID
	case "feed", "link":
		return ThreadID(i.URL)
	}
	return ""
}

// Save adds items, or refreshes what changes on ones already held. Those in Karakeep or a YouTube playlist start
// liked.
func (s *Store) Save(ctx context.Context, items ...Item) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var ids []int64
	for _, i := range items {
		var id int64
		if err := tx.QueryRowContext(ctx, `
			INSERT INTO items (source, external_id, title, url, discussion_url, section, points, comments, picture, at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (source, external_id) DO UPDATE SET
			  title = excluded.title, url = excluded.url, points = excluded.points, comments = excluded.comments,
			  picture = excluded.picture
			RETURNING id`,
			i.Source, i.ExternalID, i.Title, i.URL, i.DiscussionURL, i.Section, i.Points, i.Comments, i.Picture, i.At.Unix()).Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
		if _, err := tx.ExecContext(ctx, `DELETE FROM media WHERE item_id = ?`, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM flairs WHERE item_id = ?`, id); err != nil {
			return err
		}
		if i.Flair != "" {
			if _, err := tx.ExecContext(ctx, `INSERT INTO flairs (item_id, text) VALUES (?, ?)`, id, i.Flair); err != nil {
				return err
			}
		}
		if m := i.Media; m.Kind != "" {
			if _, err := tx.ExecContext(ctx, `INSERT INTO media (item_id, kind, width, height, hls, mp4) VALUES (?, ?, ?, ?, ?, ?)`,
				id, m.Kind, m.Width, m.Height, m.HLS, m.MP4); err != nil {
				return err
			}
		}
	}
	encoded, err := array(ids)
	if err != nil {
		return err
	}
	for _, like := range []string{likeSaved, likePlaylisted} {
		if _, err := tx.ExecContext(ctx, like+` AND id IN (SELECT value FROM json_each(?))`, encoded); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Keep saves an item and gives it as stored.
func (s *Store) Keep(ctx context.Context, i Item) (Item, error) {
	if err := s.Save(ctx, i); err != nil {
		return Item{}, err
	}
	return s.first(ctx, "source = ? AND external_id = ?", i.Source, i.ExternalID)
}

// ByID is a source's item with an ID there, or sql.ErrNoRows.
func (s *Store) ByID(ctx context.Context, source, id string) (Item, error) {
	return s.first(ctx, "source = ? AND external_id = ?", source, id)
}

// ByIDs are a source's items with any of the IDs there.
func (s *Store) ByIDs(ctx context.Context, source string, ids []string) ([]Item, error) {
	encoded, err := array(ids)
	if err != nil {
		return nil, err
	}
	return s.items(ctx, "source = ? AND external_id IN (SELECT value FROM json_each(?))", source, encoded)
}

// ByAddress is the item a link is saved as, the last bookmarked when there are several, or sql.ErrNoRows.
// Those of services with lists of their own don't count.
func (s *Store) ByAddress(ctx context.Context, address string) (Item, error) {
	items, err := s.items(ctx, "NOT "+isMedia+" AND ? IN (url, discussion_url)", address)
	return lastBookmarked(items, err)
}

func lastBookmarked(items []Item, err error) (Item, error) {
	if err != nil {
		return Item{}, err
	}
	if len(items) == 0 {
		return Item{}, sql.ErrNoRows
	}
	return slices.MaxFunc(items, func(x, y Item) int { return cmp.Compare(x.Bookmarked, y.Bookmarked) }), nil
}

// Since are a source's items from after a time.
func (s *Store) Since(ctx context.Context, source string, from time.Time) ([]Item, error) {
	return s.items(ctx, "source = ? AND at > ?", source, from.Unix())
}

// from leaves only a source's items, and with an origin only those of that subreddit, channel, show or library.
const from = `source = ?1 AND (?2 = '' OR ` + itsOrigin + ` = ?2 COLLATE NOCASE)`

// Between are a source's items from one time until another, or only those of an origin and with a progress. The shows and films
// of Stremio's library belong to no day, here and below.
func (s *Store) Between(ctx context.Context, source, origin, progress string, start, end time.Time) ([]Item, error) {
	return s.items(ctx, from+` AND at >= ?3 AND at < ?4 AND `+isDated+` AND `+progresses[progress], source, origin, start.Unix(), end.Unix())
}

// Unread are the unread items of some sources from one time until another.
func (s *Store) Unread(ctx context.Context, sources []string, start, end time.Time) ([]Item, error) {
	encoded, err := array(sources)
	if err != nil {
		return nil, err
	}
	return s.items(ctx, `NOT `+isSeen+` AND at >= ? AND at < ? AND source IN (SELECT value FROM json_each(?)) AND `+isDated, start.Unix(), end.Unix(), encoded)
}

// InPeriod are a source's items listed for a longer period, or only those of an origin.
func (s *Store) InPeriod(ctx context.Context, source, origin, period string) ([]Item, error) {
	return s.items(ctx, from+` AND id IN (SELECT item_id FROM listed WHERE period = ?3)`, source, origin, period)
}

func (s *Store) items(ctx context.Context, where string, args ...any) ([]Item, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+columns+` FROM items LEFT JOIN media ON item_id = id WHERE `+where+` ORDER BY at DESC, id DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []Item
	for rows.Next() {
		var i Item
		var at int64
		if err := rows.Scan(&i.ID, &i.Source, &i.ExternalID, &i.Title, &i.URL, &i.DiscussionURL, &i.Section, &i.Points,
			&i.Comments, &i.Picture, &at, &i.Rating, &i.Read, &i.Watch, &i.PlaylistItem, &i.Score,
			&i.Media.Kind, &i.Media.Width, &i.Media.Height, &i.Media.HLS, &i.Media.MP4, &i.Bookmarked, &i.Listed, &i.Show, &i.Length, &i.Audio, &i.Position, &i.Channel,
			&i.BookStatus, &i.BookProgress, &i.Homepage, &i.Resume, &i.Watched, &i.Flair); err != nil {
			return nil, err
		}
		i.At = time.Unix(at, 0)
		items = append(items, i)
	}
	return items, rows.Err()
}

// Item is the one with an ID, or sql.ErrNoRows.
func (s *Store) Item(ctx context.Context, id int64) (Item, error) {
	return s.first(ctx, "id = ?", id)
}

func (s *Store) first(ctx context.Context, where string, args ...any) (Item, error) {
	items, err := s.items(ctx, where, args...)
	if err != nil {
		return Item{}, err
	}
	if len(items) == 0 {
		return Item{}, sql.ErrNoRows
	}
	return items[0], nil
}

// SetPeriod replaces a longer period's posts with ones already saved, keeping those of the subreddits
// that were missed.
func (s *Store) SetPeriod(ctx context.Context, period string, posts []Item, missed []string) error {
	kept, err := array(missed)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM listed WHERE period = ? AND item_id NOT IN
		(SELECT id FROM items WHERE source = 'reddit' AND section COLLATE NOCASE IN (SELECT value FROM json_each(?)))`, period, kept); err != nil {
		return err
	}
	for _, p := range posts {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO listed SELECT ?, id FROM items WHERE source = 'reddit' AND external_id = ?`, period, p.ExternalID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SetHomepage replaces the stories on Hacker News's front page, given by their IDs there.
func (s *Store) SetHomepage(ctx context.Context, ids []string) error {
	encoded, err := array(ids)
	if err != nil {
		return err
	}
	return s.together(ctx, func(exec execute) error {
		if _, err := exec(`DELETE FROM hn_homepage`); err != nil {
			return err
		}
		_, err := exec(`INSERT OR IGNORE INTO hn_homepage SELECT value FROM json_each(?)`, encoded)
		return err
	})
}

// Tally is how many unread items a source's subreddit, channel, show or library has.
type Tally struct {
	Source, Origin string
	Unread         int
}

// Tallies count the items of each source and subreddit, ignoring its case, channel, show or library, between two
// times. Reddit's are those of a longer period when there is one, and books are every one held, as on their page.
// An origin with several cases is as in the item whose ID there sorts first, whose row MIN picks.
func (s *Store) Tallies(ctx context.Context, from, to time.Time, period string) ([]Tally, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT source, `+itsOrigin+` AS origin, SUM(NOT `+isSeen+`), MIN(external_id) FROM items
		WHERE id IN (SELECT id FROM items WHERE source = 'book'
			UNION ALL SELECT id FROM items WHERE at >= ?2 AND at < ?3 AND NOT (source = 'reddit' AND ?1 != '') AND `+isDated+`
			UNION ALL SELECT id FROM listed JOIN items ON id = item_id WHERE period = ?1 AND period != '' AND source = 'reddit')
		GROUP BY source, origin COLLATE NOCASE`, period, from.Unix(), to.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tallies []Tally
	for rows.Next() {
		var t Tally
		if err := rows.Scan(&t.Source, &t.Origin, &t.Unread, new(any)); err != nil {
			return nil, err
		}
		tallies = append(tallies, t)
	}
	return tallies, rows.Err()
}
