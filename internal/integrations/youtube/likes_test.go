package youtube_test

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/maxexcloo/today/internal/apptest"
)

func TestLikesBothWays(t *testing.T) {
	l := apptest.WithLists(t)
	l.Do(`UPDATE items SET rating = 1 WHERE id = 2`) // Liked before, so never sent or cleared.
	l.Watch("1", "")
	read := func(wantError bool) {
		t.Helper()
		l.Do(`UPDATE synced SET sent = 0`) // YouTube has had time to show it.
		if err := l.App.YouTube.ReadLikesAgain(t.Context()); (err != nil) != wantError {
			t.Fatalf("got %v", err)
		}
	}
	send := func(changes int) {
		t.Helper()
		if err := l.App.YouTube.SendLikes(t.Context()); err != nil || len(l.YouTube.Changes) != changes {
			t.Fatalf("got %v and %v", err, l.YouTube.Changes)
		}
	}
	rate := func(value string) {
		t.Helper()
		if code := l.Post("/item/2/rating", url.Values{"value": {value}}); code != http.StatusSeeOther {
			t.Fatalf("got %d", code)
		}
	}
	expect := func(rating int) {
		t.Helper()
		if got := l.Item(2).Rating; got != rating {
			t.Errorf("got %d, want %d", got, rating)
		}
	}
	read(false)
	send(0)
	expect(1)

	rate("0")
	send(1)
	if l.YouTube.Ratings["video"] != "none" {
		t.Errorf("got %v", l.YouTube.Ratings)
	}
	l.YouTube.Likes, l.YouTube.Ratings["video"] = []string{"video", "elsewhere"}, "like"
	read(false)
	expect(1)

	// Neither an error nor an empty answer takes it away.
	l.YouTube.Empty = true
	read(false)
	l.YouTube.Empty, l.YouTube.Down = false, true
	read(true)
	expect(1)
	l.YouTube.Down = false

	l.YouTube.Likes, l.YouTube.Ratings["video"] = nil, "none"
	rate("-1")
	read(false)
	expect(-1) // The press is still waiting.
	send(2)
	if l.YouTube.Ratings["video"] != "dislike" {
		t.Errorf("got %v", l.YouTube.Ratings)
	}
	l.YouTube.Ratings["video"] = "none"
	if err := l.App.YouTube.ReadLikesAgain(t.Context()); err != nil {
		t.Fatal(err)
	}
	expect(-1) // YouTube may not show what was just sent yet.
	read(false)
	expect(0)
}
