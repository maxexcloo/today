package store

import (
	"context"
	"slices"
	"time"
)

// ActiveBooks are BookOrbit's names for the statuses of a book that is being read or is to be read.
var ActiveBooks = []string{"reading", "rereading", WantToRead}

// WantToRead is the one of those for a book that isn't started.
const WantToRead = "want_to_read"

// Book is an eBook or audiobook in BookOrbit. A title, authors, time or library that is missing is left as it is.
type Book struct {
	ID       string // At BookOrbit.
	Title    string
	Authors  string
	URL      string
	Picture  string // Its cover's address here, or "" without one.
	At       time.Time
	Status   string // As BookOrbit names it, or "" when it has none.
	Progress int    // From 0 to 100.
	Library  string // The ID of its library there, or "" when it isn't known.
}

// SaveBooks adds books, or refreshes ones already held, but for what the reader did with them here. When whole,
// they include every book being read or to read, so any other is no longer either. Its new status isn't known.
func (s *Store) SaveBooks(ctx context.Context, books []Book, whole bool) error {
	if len(books) == 0 {
		return nil
	}
	return s.together(ctx, func(exec execute) error {
		var ids []string
		for _, b := range books {
			ids = append(ids, b.ID)
			at := b.At
			if at.IsZero() {
				at = time.Now()
			}
			if _, err := exec(`INSERT INTO items (source, external_id, title, url, discussion_url, section, points, comments, picture, at)
				VALUES ('book', ?1, IIF(?2 = '', 'Untitled', ?2), ?3, '', ?4, 0, 0, ?5, ?6)
				ON CONFLICT (source, external_id) DO UPDATE SET title = IIF(?2 = '', title, ?2), url = excluded.url,
				section = IIF(?4 = '', section, ?4), picture = excluded.picture, at = IIF(?7, excluded.at, at)`,
				b.ID, b.Title, b.URL, b.Authors, b.Picture, at.Unix(), !b.At.IsZero()); err != nil {
				return err
			}
			if _, err := exec(`INSERT INTO books (item_id, status, progress) SELECT id, ?2, ?3 FROM items WHERE source = 'book' AND external_id = ?1
				ON CONFLICT (item_id) DO UPDATE SET status = excluded.status, progress = excluded.progress`, b.ID, b.Status, b.Progress); err != nil {
				return err
			}
			if b.Library == "" {
				continue
			}
			if _, err := exec(`INSERT INTO book_libraries (item_id, library_id) SELECT id, ?2 FROM items WHERE source = 'book' AND external_id = ?1
				ON CONFLICT (item_id) DO UPDATE SET library_id = excluded.library_id`, b.ID, b.Library); err != nil {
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
		active, err := array(ActiveBooks)
		if err != nil {
			return err
		}
		_, err = exec(`UPDATE books SET status = '', progress = 0 WHERE status IN (SELECT value FROM json_each(?))
			AND item_id NOT IN (SELECT id FROM items WHERE source = 'book' AND external_id IN (SELECT value FROM json_each(?)))`, active, held)
		return err
	})
}

// Reading are the books being read and then those to read, each with the last added first.
func (s *Store) Reading(ctx context.Context) ([]Item, error) {
	books, err := s.Books(ctx, "")
	books = slices.DeleteFunc(books, func(i Item) bool { return !slices.Contains(ActiveBooks, i.BookStatus) })
	slices.SortStableFunc(books, func(x, y Item) int {
		switch {
		case x.BookStatus != WantToRead && y.BookStatus == WantToRead:
			return -1
		case x.BookStatus == WantToRead && y.BookStatus != WantToRead:
			return 1
		}
		return 0
	})
	return books, err
}

// Books is every book held, or only those in the library with an ID, the last added first.
func (s *Store) Books(ctx context.Context, library string) ([]Item, error) {
	return s.items(ctx, from, "book", library)
}
