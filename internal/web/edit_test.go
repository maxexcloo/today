package web_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/store"
)

type edited struct {
	Done, Left []string
	Said       string
}

// edits sends a form for several items as the script does.
func edits(t *testing.T, l *apptest.Test, form url.Values, want int) (e edited) {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/edit", strings.NewReader(form.Encode()))
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response := httptest.NewRecorder()
	l.Handler().ServeHTTP(response, request)
	if response.Code != want {
		t.Fatalf("%v: got %d, %s", form, response.Code, response.Body)
	}
	if want == http.StatusOK {
		if err := json.Unmarshal(response.Body.Bytes(), &e); err != nil {
			t.Fatal(err)
		}
	}
	return e
}

// answers sends one without scripts, and gives the page after it.
func answers(t *testing.T, l *apptest.Test, form url.Values, want int) string {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/edit", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Referer", "http://example.com/saved?sort=old")
	response := httptest.NewRecorder()
	l.Handler().ServeHTTP(response, request)
	if response.Code != want {
		t.Fatalf("%v: got %d", form, response.Code)
	}
	checkMarkup(t, "/edit", response.Body.String())
	return response.Body.String()
}

func said(t *testing.T, e edited, want string) {
	t.Helper()
	if e.Said != want {
		t.Errorf("got %+v, want %q", e, want)
	}
}

func TestReadingSeveralIsUndone(t *testing.T) {
	l := apptest.WithLists(t)
	said(t, edits(t, l, url.Values{"do": {"read"}, "item": {"1", "2", "1", "99"}}, http.StatusOK), "2 Marked as Read, 1 Didn't Change")
	if !l.Item(1).Read || !l.Item(2).Read || l.Opened(1) {
		t.Errorf("got %+v and %+v", l.Item(1), l.Item(2))
	}
	// One opened since stays read.
	l.Presses("/item/2/read", nil)
	said(t, edits(t, l, url.Values{"do": {"unread"}, "item": {"1", "2"}}, http.StatusOK), "2 Marked as Unread")
	if l.Item(1).Read || !l.Item(2).Read {
		t.Errorf("got %+v and %+v", l.Item(1), l.Item(2))
	}
}

func TestLikingSeveralSavesNone(t *testing.T) {
	l := apptest.WithLists(t)
	l.Sync(false)
	said(t, edits(t, l, url.Values{"do": {"like"}, "item": {"1", "2"}}, http.StatusOK), "2 Liked")
	l.Sync(false)
	l.Rated(1, 1)
	l.Rated(2, 1)
	if n := l.Count(`SELECT COUNT(*) FROM bookmarks`); n != 0 || len(l.Karakeep.Bookmarks) != 0 {
		t.Errorf("%d were saved, and Karakeep has %v", n, l.Karakeep.Bookmarks)
	}
	l.Unrated()
}

func TestAddingSeveralToAList(t *testing.T) {
	l := apptest.WithLists(t)
	l.Sync(false)
	if err := l.Store.Save(t.Context(), store.Item{Source: "youtube", ExternalID: "3", Title: "Another video", URL: store.VideoURL("other"), At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	// Each list takes only what is its service's.
	mine := apptest.Itoa(l.ListOf("youtube", "mine").ID)
	form := url.Values{"add": {mine}, "item": {"1", "2", "3"}}
	e := edits(t, l, form, http.StatusOK)
	said(t, e, "2 Added to mine, 1 Didn't Change")
	if !slices.Equal(e.Done, []string{"2", "3"}) || !slices.Contains(e.Left, "1") {
		t.Errorf("got %+v", e)
	}
	l.Sync(false)
	if len(l.YouTube.Entries) != 2 {
		t.Errorf("YouTube has %v", l.YouTube.Entries)
	}
	l.Rated(2, 1)

	// Adding them again sends nothing.
	edits(t, l, form, http.StatusOK)
	if n := l.Count(`SELECT COUNT(*) FROM changes`); n != 0 {
		t.Errorf("%d are to be sent", n)
	}

	said(t, edits(t, l, url.Values{"add": {apptest.Itoa(l.ListOf("karakeep", "mine").ID)}, "item": {"1"}}, http.StatusOK), "1 Added to mine")
	l.Sync(false)
	if len(l.Karakeep.Lists["mine"]) != 1 || l.Item(1).Bookmarked == 0 {
		t.Errorf("Karakeep has %v", l.Karakeep.Lists)
	}
	for _, list := range []string{apptest.Itoa(l.ListOf("karakeep", "shared").ID), "999", "none"} {
		edits(t, l, url.Values{"add": {list}, "item": {"1"}}, http.StatusNotFound)
	}
}

func TestMovingSeveral(t *testing.T) {
	l, _ := apptest.WithKept(t)
	l.Karakeep.Lists["mine"] = []string{"one"}
	l.SyncAll(false)
	mine, nested := apptest.Itoa(l.ListOf("karakeep", "mine").ID), apptest.Itoa(l.ListOf("karakeep", "nested").ID)
	said(t, edits(t, l, url.Values{"from": {mine}, "item": {"1", "3"}, "to": {nested}}, http.StatusOK), "1 Moved to mine / nested, 1 Didn't Change")
	l.SyncAll(false)
	l.SyncAll(false)
	if len(l.Karakeep.Lists["mine"]) != 0 || !slices.Equal(l.Karakeep.Lists["nested"], []string{"one"}) {
		t.Errorf("Karakeep has %v", l.Karakeep.Lists)
	}
	l.Holds("one", true)
	edits(t, l, url.Values{"from": {"mine"}, "item": {"1"}, "to": {nested}}, http.StatusNotFound)
}

func TestTakingSeveralOutOfQueue(t *testing.T) {
	l := apptest.WithPodcasts(t)
	l.Again(false)
	l.Watch("2", "later")
	l.Watch("3", "later")
	l.Watch("4", "watched")
	said(t, edits(t, l.Test, url.Values{"do": {"unqueue"}, "item": {"1", "2", "3", "4"}}, http.StatusOK), "2 Removed From Queue, 2 Didn't Change")
	l.IsWatch(2, "")
	l.IsWatch(3, "")
	l.IsWatch(4, "watched") // Which it isn't in Queue for.
}

func TestTakingSeveralOffSaved(t *testing.T) {
	l, _ := apptest.WithKept(t)
	l.Karakeep.Bookmarks["away"] = "https://example.com/away"
	l.Karakeep.Lists["nested"] = []string{"entry"}
	l.SyncAll(false)
	// None of the others deletes a bookmark.
	all := []string{"1", "3", "feed https://example.com/away"}
	mine := apptest.Itoa(l.ListOf("karakeep", "mine").ID)
	nested := apptest.Itoa(l.ListOf("karakeep", "nested").ID)
	for _, form := range []url.Values{{"do": {"like"}}, {"do": {"read"}}, {"do": {"unread"}}, {"do": {"unqueue"}}, {"from": {mine}, "to": {nested}}} {
		form["item"] = all
		edits(t, l, form, http.StatusOK)
		l.SyncAll(false)
	}
	for _, id := range []string{"one", "entry", "away"} {
		l.Holds(id, true)
	}

	// Nor does this one while a list holds it, or for one that isn't saved.
	e := edits(t, l, url.Values{"do": {"unsave"}, "item": append(all, "2")}, http.StatusOK)
	said(t, e, "2 Removed From Saved, 2 Didn't Change")
	if !slices.Contains(e.Left, "3") || !slices.Contains(e.Left, "2") {
		t.Errorf("got %+v", e)
	}
	l.SyncAll(false)
	l.Holds("one", false)
	l.Holds("away", false)
	l.Holds("entry", true)
	l.Rated(1, 1)
}

func TestTakingSeveralOffSavedWaitsForTheirLists(t *testing.T) {
	l, _ := apptest.WithKept(t)
	l.Karakeep.Broken = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) }
	edits(t, l, url.Values{"do": {"unsave"}, "item": {"1", "3"}}, http.StatusOK)
	l.SyncAll(true)
	l.Holds("one", true)
	l.Holds("entry", true)

	// A list there that isn't known here holds one of them.
	l.Karakeep.Broken = nil
	l.Karakeep.Lists["new"] = []string{"one"}
	if err := l.App.Karakeep.SyncBookmarks(t.Context()); err != nil {
		t.Fatal(err)
	}
	l.Holds("one", true)
	l.Holds("entry", false)
}

func TestOneThatFailsHoldsUpNoOther(t *testing.T) {
	l := apptest.WithLists(t)
	l.Do(`CREATE TRIGGER refused BEFORE UPDATE OF rating ON items WHEN OLD.id = 1 BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	e := edits(t, l, url.Values{"do": {"like"}, "item": {"1", "2"}}, http.StatusOK)
	said(t, e, "1 Liked, 1 Didn't Change")
	l.Rated(1, 0)
	l.Rated(2, 1)
}

func TestSeveralAtOnceAreLimited(t *testing.T) {
	l := apptest.WithLists(t)
	form := url.Values{"do": {"read"}}
	for n := range 201 {
		form.Add("item", fmt.Sprint(n+1))
	}
	edits(t, l, form, http.StatusBadRequest)
	if l.Item(1).Read {
		t.Error("one was read")
	}
	if page := answers(t, l, form, http.StatusBadRequest); !strings.Contains(page, "<h2>Choose Up to 200 Items at Once</h2>") {
		t.Errorf("got %s", page)
	}
	form["item"] = form["item"][:200]
	said(t, edits(t, l, form, http.StatusOK), "2 Marked as Read, 198 Didn't Change")
	edits(t, l, url.Values{"do": {"read"}}, http.StatusBadRequest)
	edits(t, l, url.Values{"do": {"unknown"}, "item": {"1"}}, http.StatusNotFound)
}

func TestSeveralWithoutScripts(t *testing.T) {
	l, _ := apptest.WithKept(t)
	l.Karakeep.Lists["nested"] = []string{"entry"}
	l.SyncAll(false)
	form := url.Values{"do": {"unsave"}, "item": {"1", "3"}}
	page := answers(t, l, form, http.StatusOK)
	for _, want := range []string{"<h2>Remove 2 Items From Saved?</h2>", `name="item" value="1"`, `name="item" value="3"`, `name="do" value="unsave"`, `name="sure" value="1"`, `name="back" value="/saved?sort=old"`, `<a href="/saved?sort=old">Cancel</a>`} {
		if !strings.Contains(page, want) {
			t.Errorf("no %s in %s", want, page)
		}
	}
	if n := l.Count(`SELECT COUNT(*) FROM bookmarks WHERE wanted = 0`); n != 0 {
		t.Errorf("%d came off before it was sure", n)
	}
	form.Set("sure", "1")
	form.Set("back", "/saved/hn")
	page = answers(t, l, form, http.StatusOK)
	for _, want := range []string{"<h2>1 Removed From Saved, 1 Didn&#39;t Change</h2>", "A Karakeep list holds it.", `name="item" value="3"`, `<a href="/saved/hn">Back</a>`} {
		if !strings.Contains(page, want) {
			t.Errorf("no %s in %s", want, page)
		}
	}
	if strings.Contains(page, `name="item" value="1"`) {
		t.Error("what was done is sent again")
	}
	if code := l.Post("/edit", url.Values{"do": {""}, "item": {"1"}}); code != http.StatusSeeOther {
		t.Errorf("Enter on a box gave %d", code)
	}
	form.Set("back", "//elsewhere.example/")
	if page := answers(t, l, form, http.StatusOK); strings.Contains(page, "elsewhere") {
		t.Errorf("got %s", page)
	}
}

func TestEveryCardCanBeSelected(t *testing.T) {
	l, _ := apptest.WithKept(t)
	l.Karakeep.Bookmarks["away"] = "https://example.com/away"
	l.Karakeep.Lists["mine"] = []string{"one", "away"}
	l.SyncAll(false)
	l.Watch("2", "later")
	mine := l.ListOf("karakeep", "mine").Address()
	for _, path := range []string{"/hn", "/youtube", "/saved", "/saved/hn", mine, "/queue", "/queue/playlist", "/search?q=a"} {
		for _, view := range []string{"cards", "list", "thumbnails"} {
			page := inView(l, path, view)
			checkMarkup(t, path+" as "+view, page)
			cards, boxes := strings.Count(page, "<article"), strings.Count(page, `class="pick"`)
			if cards == 0 || boxes != cards || !strings.Contains(page, `id="selecting"`) || !strings.Contains(page, `<form id="edit"`) {
				t.Errorf("%s as %s has %d boxes for %d cards", path, view, boxes, cards)
			}
		}
	}
	if page := l.Page("/saved"); !strings.Contains(page, `name="item" value="feed https://example.com/away"`) {
		t.Errorf("got %s", page)
	}
	if page := l.Page(mine); strings.Contains(page, `name="to" value="`+apptest.Itoa(l.ListOf("karakeep", "mine").ID)+`"`) || !strings.Contains(page, `name="to" value="`+apptest.Itoa(l.ListOf("karakeep", "nested").ID)+`"`) {
		t.Errorf("got %s", page)
	}
	if page := l.Page("/reddit"); strings.Contains(page, `id="selecting"`) {
		t.Error("an empty page has Select")
	}
}

func TestTakingSeveralOutOfAList(t *testing.T) {
	l, _ := apptest.WithKept(t)
	l.Karakeep.Bookmarks["away"] = "https://example.com/away"
	l.Karakeep.Bookmarks["deep"] = "https://example.com/deep"
	l.Karakeep.Lists["mine"] = []string{"one", "entry", "away"}
	l.Karakeep.Lists["nested"] = []string{"deep", "one"}
	l.SyncAll(false)
	list := l.ListOf("karakeep", "mine")
	mine, deep := apptest.Itoa(list.ID), "feed https://example.com/deep"

	// The page says which it holds itself.
	for _, view := range []string{"cards", "list", "thumbnails"} {
		page := inView(l, list.Address(), view)
		checkMarkup(t, view, page)
		if !strings.Contains(page, `name="remove" value="`+mine+`" data-from="mine"`) || !strings.Contains(page, "Remove From This List") {
			t.Errorf("%s has no way out of the list", view)
		}
		for _, box := range regexp.MustCompile(`<input[^>]*class="pick"[^>]*>`).FindAllString(page, -1) {
			if held := !strings.Contains(box, deep); strings.Contains(box, "data-here") != held {
				t.Errorf("%s: got %s", view, box)
			}
		}
	}

	// One only in the list nested in it, one in neither and one that isn't here stay as they were.
	form := url.Values{"remove": {mine}, "item": {"1", "3", "feed https://example.com/away", deep, "2", "99"}}
	e := edits(t, l, form, http.StatusOK)
	said(t, e, "3 Removed From mine, 3 Didn't Change")
	if !slices.Equal(e.Done, form["item"][:3]) {
		t.Errorf("got %+v", e)
	}
	l.SyncAll(false)
	l.SyncAll(false)
	if len(l.Karakeep.Lists["mine"]) != 0 || !slices.Equal(l.Karakeep.Lists["nested"], []string{"deep", "one"}) {
		t.Errorf("Karakeep has %v", l.Karakeep.Lists)
	}
	saved := l.Page("/saved")
	for id, title := range map[string]string{"one": "A story", "entry": "Entry", "away": "away", "deep": "deep"} {
		l.Holds(id, true)
		if !strings.Contains(saved, ">"+title+"</a>") {
			t.Errorf("Saved lost %s", title)
		}
	}
	said(t, edits(t, l, url.Values{"remove": {mine}, "item": {"1", "3"}}, http.StatusOK), "2 Didn't Change")
}

func TestTakingSeveralOutOfAPlaylist(t *testing.T) {
	l := apptest.WithLists(t)
	l.YouTube.Entries = map[string]string{"a": "video", "b": "other", "c": "third"}
	l.Sync(false)
	list := l.ListOf("youtube", "mine")
	mine := apptest.Itoa(list.ID)
	if page := l.Page(list.Address()); !strings.Contains(page, "Remove From This Playlist") || strings.Count(page, "data-here") != 3 {
		t.Errorf("got %s", page)
	}
	if page := l.Page("/youtube"); strings.Contains(page, `name="remove" value="`+mine+`" data-from`) || strings.Contains(page, "data-here") {
		t.Error("a page that isn't a list's can take items out of one")
	}
	said(t, edits(t, l, url.Values{"remove": {mine}, "item": {"2", "youtube " + store.VideoURL("other"), "1"}}, http.StatusOK), "2 Removed From mine, 1 Didn't Change")
	l.Sync(false)
	if len(l.YouTube.Entries) != 1 || l.YouTube.Entries["c"] != "third" {
		t.Errorf("YouTube has %v", l.YouTube.Entries)
	}
}

func TestTakingSeveralOutOfAListThatCannotBeEdited(t *testing.T) {
	l, _ := apptest.WithKept(t)
	l.Karakeep.Lists["shared"] = []string{"one", "entry"}
	l.SyncAll(false)
	shared := l.ListOf("karakeep", "shared")
	if page := l.Page(shared.Address()); !strings.Contains(page, `id="selecting"`) || strings.Contains(page, "Remove From This List") {
		t.Errorf("got %s", page)
	}
	for _, id := range []string{apptest.Itoa(shared.ID), apptest.Itoa(l.ListOf("karakeep", "smart").ID), "0", "999", "none"} {
		edits(t, l, url.Values{"remove": {id}, "item": {"1", "3"}}, http.StatusNotFound)
	}
	if n := l.Count(`SELECT COUNT(*) FROM changes`); n != 0 {
		t.Errorf("%d are to be sent", n)
	}
}

func TestOneThatStaysInAListHoldsUpNoOther(t *testing.T) {
	l, _ := apptest.WithKept(t)
	l.Karakeep.Lists["mine"] = []string{"one", "entry"}
	l.SyncAll(false)
	l.Do(`CREATE TRIGGER refused BEFORE INSERT ON changes WHEN NEW.url = 'https://example.com/story' BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	e := edits(t, l, url.Values{"remove": {apptest.Itoa(l.ListOf("karakeep", "mine").ID)}, "item": {"1", "3"}}, http.StatusOK)
	said(t, e, "1 Removed From mine, 1 Didn't Change")
	if !slices.Equal(e.Done, []string{"3"}) {
		t.Errorf("got %+v", e)
	}
	l.SyncAll(false)
	if !slices.Equal(l.Karakeep.Lists["mine"], []string{"one"}) {
		t.Errorf("Karakeep has %v", l.Karakeep.Lists)
	}
	l.Holds("one", true)
	l.Holds("entry", true)
}

func TestTakingSeveralOutOfAListWithoutScripts(t *testing.T) {
	l, _ := apptest.WithKept(t)
	l.Karakeep.Lists["mine"] = []string{"one", "entry"}
	l.SyncAll(false)
	mine := apptest.Itoa(l.ListOf("karakeep", "mine").ID)
	form := url.Values{"remove": {mine}, "item": {"1", "3"}}
	page := answers(t, l, form, http.StatusOK)
	for _, want := range []string{"<h2>Remove 2 Items From mine?</h2>", "Links stay in Saved and Karakeep.", `name="item" value="1"`, `name="item" value="3"`, `name="remove" value="` + mine + `"`, `name="sure" value="1"`, ">Cancel</a>"} {
		if !strings.Contains(page, want) {
			t.Errorf("no %s in %s", want, page)
		}
	}
	if n := l.Count(`SELECT COUNT(*) FROM changes`); n != 0 {
		t.Errorf("%d left before it was sure", n)
	}
	form.Set("sure", "1")
	if page := answers(t, l, form, http.StatusOK); !strings.Contains(page, "<h2>2 Removed From mine</h2>") {
		t.Errorf("got %s", page)
	}
	l.SyncAll(false)
	if len(l.Karakeep.Lists["mine"]) != 0 {
		t.Errorf("Karakeep has %v", l.Karakeep.Lists)
	}
	l.Holds("one", true)
	l.Holds("entry", true)
}
