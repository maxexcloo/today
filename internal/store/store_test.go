package store_test

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/store"
)

// Fetching an item again must not lose what the reader did with it.
func TestSaveKeepsReaderState(t *testing.T) {
	l := apptest.New(t)
	seen := time.Unix(1000, 0)
	video := store.Media{Kind: "video", Width: 1280, Height: 720, MP4: "https://reddit.example/vid/one.mp4"}
	if err := l.Store.Save(t.Context(), store.Item{Source: "hn", ExternalID: "1", Title: "Old", Points: 1, At: seen, Media: store.Media{Kind: "image"}}); err != nil {
		t.Fatal(err)
	}
	if err := l.Exec(t.Context(), `UPDATE items SET rating = 1, read = 1, watch = 'later'`); err != nil {
		t.Fatal(err)
	}
	if err := l.Store.Save(t.Context(), store.Item{Source: "hn", ExternalID: "1", Title: "New", Points: 9, At: time.Now(), Media: video}); err != nil {
		t.Fatal(err)
	}
	i, err := l.Store.Item(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if i.Title != "New" || i.Points != 9 || !i.At.Equal(seen) || i.Rating != 1 || !i.Read || i.Watch != "later" || i.Media != video {
		t.Errorf("got %+v", i)
	}
}

func TestOlderDatabaseKeepsItsVisits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "today.db")
	s, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{`DROP TABLE follows`, `DROP TABLE videos`, `INSERT INTO visits VALUES ('alpha', '` + time.Now().Format(time.DateOnly) + `', 4)`} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	s.Close()
	if s, err = store.Open(path); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if affinity, err := s.Affinity(t.Context()); err != nil || affinity["alpha"] != 4 {
		t.Errorf("got %v, %v", affinity, err)
	}
}
