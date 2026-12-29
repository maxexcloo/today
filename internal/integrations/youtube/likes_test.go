package youtube_test

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/store"
)

func rate(l *apptest.Test, id, value string) {
	l.Helper()
	if code := l.Post("/item/"+id+"/rating", url.Values{"value": {value}}); code != http.StatusSeeOther {
		l.Fatalf("got %d", code)
	}
}

func syncAll(l *apptest.Test) {
	l.Helper()
	if err := l.App.YouTube.SyncAll(l.Context()); err != nil {
		l.Fatal(err)
	}
}

func TestLikesOnYouTubeAreTakenIn(t *testing.T) {
	l := apptest.WithLists(t)
	l.Do(`UPDATE items SET rating = 1 WHERE id = 2`) // Liked only here, so never cleared.
	read := func(wantError bool) {
		t.Helper()
		if err := l.App.YouTube.ReadLikesAgain(t.Context()); (err != nil) != wantError {
			t.Fatalf("got %v", err)
		}
	}
	set := func(rating string) {
		l.YouTube.Likes, l.YouTube.Ratings["video"] = nil, rating
		if rating == "like" {
			l.YouTube.Likes = []string{"video", "elsewhere"}
		}
	}
	read(false)
	l.Rated(2, 1)
	set("dislike")
	read(false)
	l.Rated(2, 1) // What it says the first time doesn't change a rating here.
	set("like")
	read(false)
	l.Rated(2, 1)

	// Neither an error nor an empty answer takes it away.
	l.YouTube.Empty = true
	read(false)
	l.YouTube.Empty, l.YouTube.Down = false, true
	read(true)
	l.Rated(2, 1)
	l.YouTube.Down = false

	// A rating here stays until YouTube says something new.
	for value, want := range map[string]int{"0": 0, "-1": -1} {
		rate(l, "2", value)
		read(false)
		l.Rated(2, want)
	}
	set("none")
	read(false)
	l.Rated(2, 0)
	set("like")
	read(false)
	l.Rated(2, 1)
	l.Unrated()
}

func TestALikeTakenBackHereStaysSo(t *testing.T) {
	for _, there := range []string{"like", "dislike"} {
		l := apptest.WithLists(t)
		rate(l, "2", "1")
		rate(l, "2", "0")
		l.YouTube.Likes, l.YouTube.Ratings["video"] = []string{"video"}, there
		syncAll(l)
		l.Rated(2, 0)
	}
}

func TestRatingsLeftToSendStayHere(t *testing.T) {
	for _, rating := range []int{-1, 0, 1} {
		l := apptest.WithLists(t)
		l.YouTube.Entries["entry"] = "video"
		l.Do(`UPDATE items SET rating = ? WHERE id = 2`, rating)
		l.Do(`INSERT INTO unsent (item_id, kind) VALUES (2, 'like'), (1, 'read')`)
		l.Sync(false) // Even before they are settled.
		l.Rated(2, rating)
		for range 2 {
			syncAll(l)
			l.Rated(2, rating)
		}
		l.Unrated()
		if n := l.Count(`SELECT COUNT(*) FROM unsent`); n != 1 {
			t.Errorf("%d presses wait", n)
		}
	}
}

func TestPlaylistsLikeTheirVideos(t *testing.T) {
	l := apptest.WithLists(t)
	l.YouTube.Entries["entry"] = "video"
	syncAll(l)
	l.Rated(2, 1)

	// Those there before playlists liked are liked too, though the playlist hasn't changed.
	l.Do(`UPDATE items SET rating = 0 WHERE id = 2`)
	if err := l.App.YouTube.ListSync.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	syncAll(l)
	l.Rated(2, 1)

	// One that comes from its feed later starts liked.
	l.YouTube.Entries["later"] = "later"
	syncAll(l)
	if i, err := l.Store.Keep(t.Context(), store.Item{Source: "youtube", ExternalID: "3", Title: "Later", URL: store.VideoURL("later")}); err != nil || i.Rating != 1 {
		t.Errorf("got %+v, %v", i, err)
	}

	// What the reader chose since stays, though the playlist is read again.
	for value, want := range map[string]int{"0": 0, "-1": -1} {
		rate(l, "2", value)
		for _, there := range []bool{true, false, true} {
			delete(l.YouTube.Entries, "entry")
			if there {
				l.YouTube.Entries["entry"] = "video"
			}
			syncAll(l)
			l.Rated(2, want)
		}
	}

	// A like taken back on YouTube counts as well.
	rate(l, "2", "1")
	l.Do(`DELETE FROM synced WHERE kind = 'unliked'`)
	l.YouTube.Likes, l.YouTube.Ratings["video"] = []string{"video"}, "like"
	syncAll(l)
	l.YouTube.Likes, l.YouTube.Ratings["video"] = nil, "none"
	for range 2 {
		syncAll(l)
		l.Rated(2, 0)
	}

	// Taking one out there leaves the like.
	rate(l, "2", "1")
	delete(l.YouTube.Entries, "entry")
	syncAll(l)
	l.Rated(2, 1)
	if l.Item(2).Listed {
		t.Error("it is still in the playlist")
	}
	l.Unrated()
}

func TestAddingToAPlaylistLikesOnlyHere(t *testing.T) {
	for _, before := range []string{"-1", "0", "1"} {
		l := apptest.WithLists(t)
		l.YouTube.Holders = map[string]string{}
		l.Sync(false)
		rate(l, "2", before)
		mine := apptest.Itoa(l.ListOf("youtube", "mine").ID)
		l.Presses("/item/2/lists", url.Values{"add": {mine}})
		l.Rated(2, 1)
		syncAll(l)
		l.Presses("/item/2/lists", url.Values{"remove": {mine}})
		l.Rated(2, 1)
		syncAll(l)
		l.Rated(2, 1)
		if len(l.YouTube.Entries) != 0 {
			t.Errorf("got %v", l.YouTube.Entries)
		}
		l.Unrated()
	}
}
