package integration_test

import (
	"context"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
)

func TestListsAddAndRemove(t *testing.T) {
	l := apptest.WithLists(t)
	l.Sync(false)
	l.Press("add")
	l.ExpectShown(1)
	l.Sync(false)
	l.Expect(1)
	if i, _ := l.Store.Item(t.Context(), 1); i.Bookmarked == 0 || !i.Listed || len(l.Karakeep.Bookmarks) != 1 {
		t.Errorf("got %+v and %v", i, l.Karakeep.Bookmarks)
	}
	l.Press("remove")
	l.ExpectShown(0)
	l.Sync(false)
	l.Expect(0)
	if len(l.Karakeep.Bookmarks) != 1 {
		t.Error("removing it from a list deleted the bookmark")
	}
	if len(l.YouTube.Changes) != 2 {
		t.Errorf("asked YouTube for %v", l.YouTube.Changes)
	}
}

func TestListsAddThenRemoveQuickly(t *testing.T) {
	t.Run("before it is sent", func(t *testing.T) {
		l := apptest.WithLists(t)
		l.Sync(false)
		l.Press("add")
		l.Press("remove")
		l.Sync(false)
		l.Expect(0)
		if len(l.YouTube.Changes) != 0 {
			t.Errorf("asked YouTube for %v", l.YouTube.Changes)
		}
	})
	t.Run("while it is being sent", func(t *testing.T) {
		l := apptest.WithLists(t)
		l.Sync(false)
		l.Press("add")
		l.YouTube.Added = func() { l.Press("remove") }
		l.Sync(false)
		l.ExpectShown(0)
		l.Sync(false)
		l.Expect(0)
	})
}

func TestListsKeepWhatWasPutThereElsewhere(t *testing.T) {
	l := apptest.WithLists(t)
	l.Sync(false)
	l.Karakeep.Bookmarks["old"], l.Karakeep.Lists["mine"] = "https://example.com/story", []string{"old"}
	l.YouTube.Entries["first"] = "video"

	// The pages don't show it yet, so adding and undoing that changes nothing there.
	l.Press("add")
	l.Press("remove")
	l.Sync(false)
	l.Expect(1)
	l.Press("add")
	l.Sync(false)
	l.Expect(1)
	if len(l.YouTube.Changes) != 0 {
		t.Errorf("asked YouTube for %v", l.YouTube.Changes)
	}

	// Removing it once it is shown takes out every copy, and nothing else.
	l.YouTube.Entries["again"], l.YouTube.Entries["other"] = "video", "another"
	l.Karakeep.Bookmarks["other"], l.Karakeep.Lists["mine"] = "https://example.com/other", []string{"old", "other"}
	l.Press("remove")
	l.Sync(false)
	l.Expect(1)
	if l.YouTube.Entries["other"] == "" || !slices.Equal(l.Karakeep.Lists["mine"], []string{"other"}) || len(l.Karakeep.Bookmarks) != 2 {
		t.Errorf("got %v and %v", l.YouTube.Entries, l.Karakeep.Lists)
	}
	if page := l.Page("/playlist?list=mine"); strings.Count(page, "<article") != 1 || !strings.Contains(page, `value="https://www.youtube.com/watch?v=another"`) {
		t.Errorf("got %s", page)
	}
}

func TestListsWaitWhileAServiceIsDown(t *testing.T) {
	l := apptest.WithLists(t)
	l.Sync(false)
	l.Karakeep.Down, l.YouTube.Down = true, true
	l.Press("add")
	l.Post("/lists", url.Values{"service": {"karakeep"}, "title": {"New"}})
	l.Sync(true)
	l.ExpectShown(1)
	l.Karakeep.Down, l.YouTube.Down = false, false
	l.Sync(false)
	l.Expect(1)
	if _, made := l.Karakeep.Lists["New"]; !made || l.List("New").Remote != "New" {
		t.Errorf("got %v", l.Karakeep.Lists)
	}
}

func TestListsThatCannotBeChanged(t *testing.T) {
	l := apptest.WithLists(t)
	l.Sync(false)
	for _, title := range []string{"smart", "shared"} {
		if code := l.Post("/item/1/lists", url.Values{"add": {apptest.Itoa(l.List(title).ID)}}); code != http.StatusNotFound {
			t.Errorf("%s: got %d", title, code)
		}
	}
	if name := l.List("nested").Name(); name != "mine / nested" {
		t.Errorf("got %q", name)
	}
	if lists, _ := l.Lists(t.Context(), "title = 'behind-queue'"); len(lists) != 0 {
		t.Error("the Today playlist can be changed")
	}
	response := httptest.NewRecorder()
	l.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/", nil))
	if page := response.Body.String(); !strings.Contains(page, `title="mine / nested" >mine / nested</button>`) || !strings.Contains(page, `title="smart" disabled>smart</button>`) || !strings.Contains(page, `title="shared" disabled>shared</button>`) {
		t.Error("the menu has the wrong lists")
	}
}

func TestNestedListsAreMerged(t *testing.T) {
	l := apptest.WithLists(t)
	l.Karakeep.Bookmarks = map[string]string{"both": "https://example.com/both", "one": "https://example.com/one"}
	l.Karakeep.Lists["nested"], l.Karakeep.Lists["deeper"] = []string{"both"}, []string{"one", "both"}
	l.Sync(false)
	lists, err := l.Lists(t.Context(), "service = 'karakeep' AND title = 'mine'")
	if err != nil || len(lists) != 1 || lists[0].Count != 2 || !lists[0].Nests {
		t.Fatalf("got %+v, %v", lists, err)
	}
	mine := lists[0]
	shown := func(want ...string) {
		t.Helper()
		items, err := l.Store.Contents(t.Context(), mine)
		var got []string
		for _, i := range items {
			got = append(got, i.Title)
		}
		slices.Sort(got)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("got %q, %v", got, err)
		}
	}
	shown("both", "one")
	if got := l.Find("both", apptest.Itoa(mine.ID)); len(got) != 1 {
		t.Errorf("search found %q", got)
	}
	// The parent keeps its nested lists after a new name, before Karakeep has it.
	if code := l.Post("/lists/"+apptest.Itoa(mine.ID)+"/rename", url.Values{"title": {"renamed"}}); code != http.StatusSeeOther {
		t.Fatalf("got %d", code)
	}
	shown("both", "one")
	if code := l.Post("/item/0/lists", url.Values{"remove": {apptest.Itoa(l.List("deeper").ID)}, "url": {"https://example.com/one"}}); code != http.StatusSeeOther {
		t.Fatalf("got %d", code)
	}
	shown("both")
	if err := l.ListSync("karakeep").Sync(t.Context()); err == nil {
		t.Error("the fake has no renaming, so this should fail")
	}
	if !slices.Equal(l.Karakeep.Lists["deeper"], []string{"both"}) || !slices.Equal(l.Karakeep.Lists["nested"], []string{"both"}) {
		t.Errorf("got %v", l.Karakeep.Lists)
	}
}

func TestMovingBetweenLists(t *testing.T) {
	l := apptest.WithLists(t)
	l.Karakeep.Bookmarks = map[string]string{"away": "https://example.com/away"}
	l.Karakeep.Lists = map[string][]string{"mine": {"away"}, "other": nil}
	l.Sync(false)
	from, err := l.Lists(t.Context(), "service = 'karakeep' AND title = 'mine'")
	if err != nil || len(from) != 1 {
		t.Fatalf("got %v, %v", from, err)
	}
	to := l.List("other")
	move := func(from, to store.List) {
		t.Helper()
		if code := l.Post("/item/0/move", url.Values{"url": {"https://example.com/away"}, "from": {apptest.Itoa(from.ID)}, "to": {apptest.Itoa(to.ID)}}); code != http.StatusSeeOther {
			t.Fatalf("got %d", code)
		}
	}
	expect := func(when string, mine, other int) {
		t.Helper()
		if len(l.Karakeep.Lists["mine"]) != mine || len(l.Karakeep.Lists["other"]) != other || len(l.Karakeep.Bookmarks) != 1 {
			t.Errorf("%s: got %v and %v", when, l.Karakeep.Lists, l.Karakeep.Bookmarks)
		}
	}
	l.Karakeep.Refuses = "other"
	move(from[0], to)
	if items, err := l.Store.Contents(t.Context(), to); err != nil || len(items) != 1 || items[0].Source != "link" || items[0].Title != "away" {
		t.Errorf("the new list shows %+v, %v", items, err)
	}
	for range 2 {
		if err := l.SyncLists("karakeep"); err == nil {
			t.Error("the refusal was lost")
		}
		expect("refused", 1, 0)
	}
	l.Karakeep.Refuses = ""
	l.Sync(false) // Adds it there,
	l.Sync(false) // then takes it out here.
	expect("moved", 0, 1)

	// Moving it on and back before a sync leaves it where it was.
	move(to, from[0])
	move(from[0], to)
	l.Sync(false)
	l.Sync(false)
	expect("moved back", 0, 1)

	var created bool
	if err := l.DB.QueryRowContext(t.Context(), `SELECT MAX(created) FROM bookmarks`).Scan(&created); err != nil || created {
		t.Errorf("counts as created here: %v, %v", created, err)
	}
}

// readShelf runs after once the lists are read, as if that happened while they were on their way.
type readShelf struct {
	integration.Editor
	after func()
}

func (s readShelf) Lists(ctx context.Context) ([]store.List, error) {
	lists, err := s.Editor.Lists(ctx)
	s.after()
	return lists, err
}

func TestDeletingAList(t *testing.T) {
	for service, title := range map[string]string{"karakeep": "mine", "youtube": "other"} {
		t.Run(service, func(t *testing.T) {
			l := apptest.WithLists(t)
			l.Karakeep.Bookmarks["one"], l.Karakeep.Lists["mine"], l.Karakeep.Lists["other"] = "https://example.com/one", []string{"one"}, nil
			l.YouTube.Holders, l.YouTube.Others = map[string]string{"first": "other"}, []string{"other"}
			l.YouTube.Entries["first"] = "one"
			l.Sync(false)
			doomed := l.ListOf(service, title)
			path := "/lists/" + apptest.Itoa(doomed.ID) + "/delete"
			if page := l.Page(path); !strings.Contains(page, "Delete "+title+"?") {
				t.Errorf("got %s", page)
			}
			items := map[string]string{"karakeep": "1", "youtube": "2"}
			if code := l.Post("/item/"+items[service]+"/lists", url.Values{"add": {apptest.Itoa(doomed.ID)}}); code != http.StatusSeeOther {
				t.Fatalf("got %d", code)
			}

			l.Karakeep.Refuses, l.YouTube.Spent = title, true
			if code := l.Post(path, nil); code != http.StatusBadGateway || l.ListOf(service, title).Count != 2 {
				t.Errorf("refusing gave %d", code)
			}
			l.Karakeep.Refuses, l.YouTube.Spent = "", false
			l.Karakeep.Down, l.YouTube.Down = true, true
			if code := l.Post(path, nil); code != http.StatusBadGateway || l.ListOf(service, title).Count != 2 {
				t.Errorf("being down gave %d", code)
			}
			l.Karakeep.Down, l.YouTube.Down = false, false

			// It goes while the lists are being read, and one with its name is made at once.
			lists := l.ListSync(service)
			shelf := lists.Shelf
			lists.Shelf = readShelf{shelf.(integration.Editor), func() {
				for range 2 {
					if code := l.Post(path, nil); code != http.StatusSeeOther {
						t.Errorf("got %d", code)
					}
				}
				l.Do(`INSERT INTO lists (id, service, title, remote_id) VALUES ((SELECT MAX(id) + 1 FROM (SELECT id FROM lists UNION ALL SELECT list_id FROM deleted)), ?, ?, '')`, service, title)
			}}
			err := l.SyncLists(service)
			lists.Shelf = shelf
			if err != nil && service == "karakeep" {
				t.Fatal(err)
			}
			if again := l.ListOf(service, title); again.ID == doomed.ID || again.Count != 0 {
				t.Errorf("got %+v back", again)
			}
			if n := l.Count(`SELECT (SELECT COUNT(*) FROM changes) + (SELECT COUNT(*) FROM entries JOIN deleted USING (list_id))`); n != 0 {
				t.Errorf("%d are left for it", n)
			}
			if len(l.Karakeep.Bookmarks) != 1 {
				t.Errorf("got %v", l.Karakeep.Bookmarks)
			}
			if service == "karakeep" {
				if nested := l.List("nested"); nested.Name() != "nested" && nested.Name() != "mine / nested" || len(nested.Above) != 1 {
					t.Errorf("got %+v", nested)
				}
				if _, kept := l.Karakeep.Lists["nested"]; !kept {
					t.Error("the nested list went too")
				}
			}
		})
	}
	l := apptest.WithLists(t)
	l.Sync(false)
	if code := l.Post("/lists/"+apptest.Itoa(l.List("shared").ID)+"/delete", nil); code != http.StatusNotFound || len(l.Karakeep.Lists) != 4 {
		t.Errorf("another's list gave %d", code)
	}
}

func TestDeletingAListEndsMovesToIt(t *testing.T) {
	l := apptest.WithLists(t)
	l.Karakeep.Bookmarks["one"], l.Karakeep.Lists["mine"], l.Karakeep.Lists["other"] = "https://example.com/one", []string{"one"}, nil
	l.Sync(false)
	mine, other := l.ListOf("karakeep", "mine"), l.List("other")
	if code := l.Post("/item/0/move", url.Values{"url": {"https://example.com/one"}, "from": {apptest.Itoa(mine.ID)}, "to": {apptest.Itoa(other.ID)}}); code != http.StatusSeeOther {
		t.Fatalf("got %d", code)
	}
	if code := l.Post("/lists/"+apptest.Itoa(other.ID)+"/delete", nil); code != http.StatusSeeOther {
		t.Fatalf("got %d", code)
	}
	l.Sync(false)
	l.Sync(false)
	if len(l.Karakeep.Lists["mine"]) != 1 || l.ListOf("karakeep", "mine").Count != 1 {
		t.Errorf("got %v", l.Karakeep.Lists)
	}
}

func TestMovingBetweenPlaylists(t *testing.T) {
	l := apptest.WithLists(t)
	l.YouTube.Holders, l.YouTube.Others = map[string]string{"first": "mine"}, []string{"other"}
	l.YouTube.Entries["first"] = "video"
	l.Sync(false)
	mine, other := l.ListOf("youtube", "mine"), l.ListOf("youtube", "other")
	move := func() {
		t.Helper()
		if code := l.Post("/item/2/move", url.Values{"from": {apptest.Itoa(mine.ID)}, "to": {apptest.Itoa(other.ID)}}); code != http.StatusSeeOther {
			t.Fatalf("got %d", code)
		}
		l.Sync(false)
		l.Sync(false)
	}
	l.YouTube.Refuses = map[string]string{"video": "videoNotFound"}
	move()
	if !maps.Equal(l.YouTube.Holders, map[string]string{"first": "mine"}) || l.ListOf("youtube", "mine").Count != 1 {
		t.Errorf("a refused video is in %v", l.YouTube.Holders)
	}
	l.YouTube.Refuses = nil
	move()
	if len(l.YouTube.Entries) != 1 || l.YouTube.Entries["first"] != "" || l.ListOf("youtube", "mine").Count != 0 || l.ListOf("youtube", "other").Count != 1 {
		t.Errorf("got %v", l.YouTube.Entries)
	}
	if want := []string{"POST /playlistItems", "POST /playlistItems", "DELETE /playlistItems"}; !slices.Equal(l.YouTube.Changes, want) {
		t.Errorf("asked YouTube for %v", l.YouTube.Changes)
	}
}

func TestEmptyListsKeepThoseHeld(t *testing.T) {
	l := apptest.WithLists(t)
	l.Karakeep.Bookmarks["one"], l.Karakeep.Lists["mine"], l.YouTube.Entries["one"] = "https://example.com/one", []string{"one"}, "one"
	l.Sync(false)
	l.Do(`UPDATE lists SET read_at = 0`)
	l.Karakeep.Lists, l.YouTube.Empty = nil, true
	k, y := l.SyncLists("karakeep"), l.SyncLists("youtube")
	if k == nil || y == nil {
		t.Errorf("got %v and %v", k, y)
	}
	l.ExpectShown(1)
}
