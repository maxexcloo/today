package main

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

const likeOn = `value="0" data-on="1" aria-pressed="true" title="Like"`

func (t listsTest) presses(path string, form url.Values) {
	t.Helper()
	if code := t.post(path, form); code != http.StatusSeeOther {
		t.Fatalf("%s: got %d", path, code)
	}
}

func (t listsTest) rated(id int64, want int) {
	t.Helper()
	if got := t.item(id).Rating; got != want {
		t.Errorf("item %d is rated %d, want %d", id, got, want)
	}
}

// likes sends what is queued and checks how many ratings YouTube was sent in all.
func (t listsTest) likes(want int) {
	t.Helper()
	if err := t.app.sendLikes(t.Context()); err != nil {
		t.Fatal(err)
	}
	sent := 0
	for _, change := range t.youtube.changes {
		if change == "POST /videos/rate" {
			sent++
		}
	}
	if sent != want {
		t.Errorf("asked YouTube for %v", t.youtube.changes)
	}
}

func TestSavingLikes(t *testing.T) {
	for name, save := range map[string]func(l listsTest){
		"Bookmark": func(l listsTest) { l.mark("1") },
		"Add Link": func(l listsTest) { l.presses("/save", url.Values{"url": {"https://example.com/story"}}) },
		"Add Link to a list": func(l listsTest) {
			l.presses("/save", url.Values{"url": {"https://example.com/story"}, "list": {itoa(l.listOf("karakeep", "mine").ID)}})
		},
		"a Karakeep list": func(l listsTest) {
			l.presses("/item/1/lists", url.Values{"add": {itoa(l.listOf("karakeep", "mine").ID)}})
		},
	} {
		for _, before := range []string{"-1", "0", "1"} {
			t.Run(name+" when rated "+before, func(t *testing.T) {
				l := testSave(t)
				l.presses("/item/1/rating", url.Values{"value": {before}})
				save(l)
				l.rated(1, 1)
				l.rated(2, 0)
				if l.item(1).Bookmarked == 0 || !strings.Contains(l.page("/"), likeOn) {
					t.Errorf("got %+v", l.item(1))
				}
				l.likes(0)
			})
		}
	}
}

func TestSavingAnEntryThatIsNoItemLikesIt(t *testing.T) {
	l, _ := testKept(t)
	l.karakeep.bookmarks["away"] = "https://example.com/away"
	l.syncAll(false)
	l.presses("/item/0/lists", url.Values{"add": {itoa(l.listOf("karakeep", "mine").ID)}, "source": {"feed"}, "url": {"https://example.com/away"}})
	if n := l.count(`SELECT COUNT(*) FROM items WHERE rating = 1 AND url = 'https://example.com/away'`); n != 1 {
		t.Errorf("%d are liked", n)
	}
}

func TestBookmarkedVideoIsLikedOnYouTube(t *testing.T) {
	l := testLists(t)
	l.sync(false)
	bookmark := func(value string) {
		t.Helper()
		l.presses("/item/2/bookmark", url.Values{"value": {value}})
	}
	l.presses("/item/2/rating", url.Values{"value": {"-1"}})
	l.likes(1)
	bookmark("1")
	l.likes(2)
	if l.youtube.ratings["video"] != "like" {
		t.Errorf("got %v", l.youtube.ratings)
	}
	bookmark("0")
	l.rated(2, 1)
	bookmark("1")
	if n := l.count(`SELECT COUNT(*) FROM unsent WHERE kind = 'like'`); n != 0 {
		t.Error("a video already liked is to be sent again")
	}
	l.likes(2)
	l.presses("/item/2/rating", url.Values{"value": {"0"}})
	if l.item(2).Bookmarked == 0 {
		t.Error("turning Like off took the bookmark")
	}
}

func TestBookmarkingAgainDoesNotLike(t *testing.T) {
	// One is bookmarked here, and another only in Karakeep.
	l, _ := testKept(t)
	l.mark("1")
	l.rated(1, 0)
	l.presses("/item/2/bookmark", url.Values{"value": {"1"}})
	l.presses("/item/2/rating", url.Values{"value": {"-1"}})
	l.presses("/item/2/bookmark", url.Values{"value": {"1"}})
	l.rated(2, -1)
}

func TestTakingOutOfAListLeavesTheLike(t *testing.T) {
	l := testLists(t)
	l.sync(false)
	l.press("add")
	l.press("remove")
	l.rated(1, 1)
	l.rated(2, 0) // Playlists don't like.
	l.mark("0")
	l.rated(1, 1)
}

func TestWhatDoesNotLike(t *testing.T) {
	l := testLists(t)
	l.karakeep.bookmarks["one"], l.karakeep.lists["mine"] = "https://example.com/story", []string{"one"}
	l.sync(false)
	l.later("2", "later")
	l.presses("/item/2/move", url.Values{"from": {"0"}, "to": {itoa(l.listOf("youtube", "mine").ID)}})
	l.presses("/item/1/move", url.Values{"from": {itoa(l.listOf("karakeep", "mine").ID)}, "to": {itoa(l.listOf("karakeep", "nested").ID)}})
	l.sync(false)
	l.later("2", "watched")
	if l.item(1).Bookmarked == 0 || len(l.karakeep.lists["nested"]) != 1 {
		t.Errorf("got %+v and %v", l.item(1), l.karakeep.lists)
	}
	l.rated(1, 0)
	l.rated(2, 0)
	l.likes(0)
}

func TestWhatServicesSayDoesNotLike(t *testing.T) {
	l, m := testKept(t)
	l.feeds(false)
	l.karakeep.lists["mine"] = []string{"one"}
	l.youtube.entries["entry"] = "video"
	m.change(2, func(e *testEntry) { e.starred = true })
	m.change(3, func(e *testEntry) { e.starred = true })
	for range 2 {
		l.feeds(false)
		l.sync(false)
		l.syncAll(false)
	}
	if l.item(3).Bookmarked == 0 || l.item(2).Watch != "later" || !l.item(1).Listed {
		t.Errorf("got %+v, %+v and %+v", l.item(1), l.item(2), l.item(3))
	}
	for id := range int64(3) {
		l.rated(id+1, 0)
	}
	l.likes(0)

	// Nor does sending a save again after its like was taken back.
	l.karakeep.down = true
	l.presses("/item/2/bookmark", url.Values{"value": {"1"}})
	l.presses("/item/2/rating", url.Values{"value": {"0"}})
	l.syncAll(true)
	l.karakeep.down = false
	l.syncAll(false)
	l.rated(2, 0)
}

func TestSavingAndLikingHappenTogether(t *testing.T) {
	for _, refused := range []string{"UPDATE OF rating ON items", "INSERT ON changes"} {
		l := testSave(t)
		mine := itoa(l.listOf("karakeep", "mine").ID)
		l.do(`CREATE TRIGGER refused BEFORE ` + refused + ` BEGIN SELECT RAISE(ABORT, 'refused'); END`)
		forms := map[string]url.Values{"/item/1/lists": {"add": {mine}}, "/save": {"list": {mine}, "url": {"https://example.com/story"}}}
		if strings.Contains(refused, "rating") {
			forms["/item/1/bookmark"] = url.Values{"value": {"1"}}
		}
		for path, form := range forms {
			if code := l.post(path, form); code != http.StatusInternalServerError {
				t.Errorf("%s: got %d", path, code)
			}
			l.rated(1, 0)
			if n := l.count(`SELECT (SELECT COUNT(*) FROM bookmarks) + (SELECT COUNT(*) FROM changes) + (SELECT COUNT(*) FROM unsent)`); n != 0 || l.item(1).Bookmarked != 0 {
				t.Errorf("%s: %d rows were kept", path, n)
			}
		}
	}
}
