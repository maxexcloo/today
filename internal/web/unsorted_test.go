package web_test

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/store"
)

// unsorted checks which bookmarks Unsorted has, by title.
func unsorted(t *testing.T, l *apptest.Test, want ...string) {
	t.Helper()
	page := l.Page("/saved/unsorted?sort=title")
	var got []string
	for _, found := range apptest.CardTitle.FindAllStringSubmatch(page, -1) {
		got = append(got, found[1])
	}
	if !slices.Equal(got, want) {
		t.Errorf("Unsorted has %q, want %q", got, want)
	}
	if listed := strings.Contains(l.Page("/saved"), `href="/saved/unsorted"`); listed != (len(want) > 0) {
		t.Errorf("its being in the sidebar is %t", listed)
	}
}

// withUnsorted has a bookmark in no list and one in each kind of list.
func withUnsorted(t *testing.T) *apptest.Test {
	l := apptest.WithLists(t)
	l.Karakeep.Lists["deeper"] = nil
	for _, id := range []string{"loose", "mine", "nested", "deeper", "shared", "smart"} {
		l.Karakeep.Bookmarks[id] = "https://example.com/" + id
		if id != "loose" {
			l.Karakeep.Lists[id] = []string{id}
		}
	}
	l.SyncAll(false)
	return l
}

// filing is the form that adds a bookmark to a list or removes it.
func filing(id, press string, list store.List) url.Values {
	return url.Values{"source": {"feed"}, "url": {"https://example.com/" + id}, press: {apptest.Itoa(list.ID)}}
}

func TestUnsortedIsInNoneOfTheReadersLists(t *testing.T) {
	l := withUnsorted(t)
	unsorted(t, l, "loose", "shared", "smart")
	page := l.Page("/saved/unsorted")
	checkMarkup(t, "/saved/unsorted", page)
	if strings.Count(page, `popovertarget="lists-`) != 3 || !strings.Contains(page, `popovertarget="add-link"`) || !strings.Contains(page, "<title>Saved: Unsorted · Today") {
		t.Errorf("got %s", page)
	}
	// What only someone else has in a list they share isn't the reader's to sort.
	delete(l.Karakeep.Bookmarks, "shared")
	if err := l.Store.SetKept(t.Context(), nil, []string{"loose", "mine", "nested", "deeper", "smart"}); err != nil {
		t.Fatal(err)
	}
	unsorted(t, l, "loose", "smart")
}

func TestUnsortedGoesByChangesStillToBeSent(t *testing.T) {
	l := withUnsorted(t)
	mine, nested, deeper := l.ListOf("karakeep", "mine"), l.ListOf("karakeep", "nested"), l.ListOf("karakeep", "deeper")
	l.Presses("/item/0/lists", filing("loose", "add", mine))
	l.Presses("/item/0/lists", filing("deeper", "remove", deeper))
	unsorted(t, l, "deeper", "shared", "smart")
	// One moved is in one of them throughout.
	l.Presses("/item/0/move", url.Values{"source": {"feed"}, "url": {"https://example.com/mine"}, "from": {apptest.Itoa(mine.ID)}, "to": {apptest.Itoa(nested.ID)}})
	unsorted(t, l, "deeper", "shared", "smart")
	l.SyncAll(false)
	l.SyncAll(false)
	unsorted(t, l, "deeper", "shared", "smart")
	if !slices.Contains(l.Karakeep.Lists["mine"], "loose") || len(l.Karakeep.Lists["deeper"]) != 0 || !slices.Contains(l.Karakeep.Lists["nested"], "mine") {
		t.Errorf("Karakeep has %v", l.Karakeep.Lists)
	}
	// A story just saved here is there before Karakeep has it.
	l.Presses("/item/1/save", url.Values{"value": {"1"}})
	unsorted(t, l, "A story", "deeper", "shared", "smart")
}

func TestUnsortedStaysWhenListsAreNotRead(t *testing.T) {
	l := withUnsorted(t)
	l.Karakeep.Down = true
	l.SyncAll(true)
	unsorted(t, l, "loose", "shared", "smart")
	l.Karakeep.Down = false

	// Moved there from a list that is read to a new one that isn't, and to one that was.
	l.Karakeep.Lists["mine"], l.Karakeep.Lists["nested"] = nil, nil
	l.Karakeep.Lists["other"], l.Karakeep.Unread = []string{"mine", "nested"}, "other"
	for range 2 {
		l.SyncAll(true)
		unsorted(t, l, "loose", "shared", "smart")
	}
	// What is done here counts all the same.
	l.Presses("/item/0/lists", filing("deeper", "remove", l.ListOf("karakeep", "deeper")))
	l.Presses("/item/0/lists", filing("loose", "add", l.ListOf("karakeep", "nested")))
	unsorted(t, l, "deeper", "shared", "smart")
	l.SyncAll(true)
	unsorted(t, l, "deeper", "shared", "smart")

	l.Karakeep.Unread, l.Karakeep.Lists["other"] = "", []string{"mine"}
	l.SyncAll(false)
	unsorted(t, l, "deeper", "nested", "shared", "smart")
	if n := l.Count(`SELECT COUNT(*) FROM filed`); n != 0 {
		t.Errorf("%d are still kept from before", n)
	}
}

func TestDeletingAListLeavesItsBookmarksUnsorted(t *testing.T) {
	l := withUnsorted(t)
	l.Karakeep.Unread = "nested" // So that what the lists held before is kept.
	l.SyncAll(true)
	if code := l.Post("/lists/"+apptest.Itoa(l.ListOf("karakeep", "mine").ID)+"/delete", nil); code != http.StatusSeeOther {
		t.Fatalf("got %d", code)
	}
	unsorted(t, l, "loose", "mine", "shared", "smart")
}

func TestUnsortedLeavesTheSidebarOnceEmpty(t *testing.T) {
	l := apptest.WithLists(t)
	l.Karakeep.Bookmarks["one"], l.Karakeep.Lists["mine"] = "https://example.com/one", []string{"one"}
	l.SyncAll(false)
	unsorted(t, l)
	if page := l.Page("/saved/unsorted"); !strings.Contains(page, "Nothing Unsorted") || !strings.Contains(apptest.Sidebar.FindString(page), `href="/saved/unsorted"  aria-current="page"`) {
		t.Errorf("got %s", page)
	}
}
