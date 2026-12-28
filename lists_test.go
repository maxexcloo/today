package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// serveList answers for the lists, of which "smart" is a smart list and "shared" one the reader
// can only view.
func (k *testKarakeep) serveList(w http.ResponseWriter, r *http.Request, path []string) {
	switch {
	case len(path) == 1 && r.Method == http.MethodPost:
		var added struct{ Name, Icon string }
		json.NewDecoder(r.Body).Decode(&added)
		if added.Icon == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		k.lists[added.Name] = nil
		json.NewEncoder(w).Encode(map[string]string{"id": added.Name})
	case len(path) == 1:
		var lists []any
		for id := range k.lists {
			l := map[string]any{"id": id, "name": id, "parentId": nil, "type": "manual", "userRole": "owner"}
			switch id {
			case "smart":
				l["type"] = "smart"
			case "shared":
				l["userRole"] = "viewer"
			case "nested":
				l["parentId"] = "mine"
			case "deeper":
				l["parentId"] = "nested"
			}
			lists = append(lists, l)
		}
		json.NewEncoder(w).Encode(map[string]any{"lists": lists})
	case len(path) == 3:
		var bookmarks []any
		for _, id := range k.lists[path[1]] {
			bookmarks = append(bookmarks, map[string]any{"id": id, "title": id, "createdAt": time.Now(), "content": map[string]string{"type": "link", "url": k.bookmarks[id]}})
		}
		json.NewEncoder(w).Encode(map[string]any{"bookmarks": bookmarks, "nextCursor": nil})
	case r.Method == http.MethodPut && path[1] != k.refuses && path[1] != "smart" && path[1] != "shared":
		if !slices.Contains(k.lists[path[1]], path[3]) {
			k.lists[path[1]] = append(k.lists[path[1]], path[3])
		}
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodDelete && slices.Contains(k.lists[path[1]], path[3]):
		k.lists[path[1]] = slices.DeleteFunc(k.lists[path[1]], func(id string) bool { return id == path[3] })
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusBadRequest)
	}
}

// testYouTube holds one playlist's entries, by their IDs, and the changes asked of it.
type testYouTube struct {
	changes []string
	down    bool
	refuses map[string]string // The reasons for not adding videos.
	full    bool
	spent   bool
	empty   bool // Whether it gives no entries or ratings by mistake.
	entries map[string]string
	likes   []string          // The playlist of liked videos.
	ratings map[string]string // By video.
	added   func()            // Runs before an addition is answered.
}

func (y *testYouTube) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		y.changes = append(y.changes, r.Method+" "+r.URL.Path)
	}
	items := []any{}
	switch {
	case y.down:
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	case y.spent:
		refuse(w, http.StatusForbidden, "quotaExceeded")
		return
	case r.URL.Path == "/channels":
		items = append(items, object{"contentDetails": object{"relatedPlaylists": object{"likes": "likes"}}})
	case r.URL.Path == "/videos/rate":
		y.ratings[r.FormValue("id")] = r.FormValue("rating")
		return
	case y.empty && r.URL.Path != "/playlists":
	case r.URL.Path == "/videos/getRating":
		for _, id := range strings.Split(r.FormValue("id"), ",") {
			items = append(items, object{"videoId": id, "rating": cmp.Or(y.ratings[id], "none")})
		}
	case r.FormValue("playlistId") == "likes":
		for _, id := range y.likes {
			items = append(items, object{"id": id, "contentDetails": object{"videoId": id}})
		}
	case r.Method == http.MethodPost:
		var added struct {
			Snippet struct{ ResourceID struct{ VideoID string } }
		}
		json.NewDecoder(r.Body).Decode(&added)
		if why := y.refuses[added.Snippet.ResourceID.VideoID]; why != "" {
			refuse(w, http.StatusNotFound, why)
			return
		}
		if y.full {
			refuse(w, http.StatusForbidden, "playlistContainsMaximumNumberOfVideos")
			return
		}
		id := fmt.Sprint("entry", len(y.changes))
		y.entries[id] = added.Snippet.ResourceID.VideoID
		if y.added != nil {
			y.added()
		}
		json.NewEncoder(w).Encode(map[string]string{"id": id})
		return
	case r.Method == http.MethodDelete:
		if y.entries[r.FormValue("id")] == "" {
			w.WriteHeader(http.StatusNotFound)
		}
		delete(y.entries, r.FormValue("id"))
		return
	case r.URL.Path == "/playlists":
		for _, id := range []string{"behind-later", "mine"} {
			items = append(items, map[string]any{"id": id, "snippet": map[string]string{"title": id}, "contentDetails": map[string]int{"itemCount": len(y.entries)}})
		}
	default:
		for id, video := range y.entries {
			if want := r.FormValue("videoId"); (want == "" || want == video) && (r.FormValue("id") == "" || slices.Contains(strings.Split(r.FormValue("id"), ","), id)) {
				items = append(items, map[string]any{"id": id, "snippet": map[string]string{"title": video, "videoOwnerChannelTitle": "A channel"}, "contentDetails": map[string]string{"videoId": video}})
			}
		}
	}
	json.NewEncoder(w).Encode(map[string]any{"items": items})
}

// refuse answers as YouTube does, with the reason beyond what errors show.
func refuse(w http.ResponseWriter, code int, why string) {
	w.WriteHeader(code)
	message := strings.Repeat("Long. ", 60)
	json.NewEncoder(w).Encode(object{"error": object{"code": code, "message": message, "errors": []object{{"message": message, "reason": why}}}})
}

type listsTest struct {
	*testing.T
	app      *app
	karakeep *testKarakeep
	youtube  *testYouTube
}

// testLists has a story as item 1 and a video as item 2, both in no list.
func testLists(t *testing.T) listsTest {
	store, err := openStore(filepath.Join(t.TempDir(), "today.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.db.Close() })
	if err := store.save(t.Context(), item{Source: "hn", ExternalID: "1", Title: "A story", URL: "https://example.com/story", At: time.Now()},
		item{Source: "youtube", ExternalID: "2", Title: "A video", URL: "https://www.youtube.com/watch?v=video", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	k := &testKarakeep{bookmarks: map[string]string{}, lists: map[string][]string{"mine": nil, "nested": nil, "shared": nil, "smart": nil}}
	y := &testYouTube{entries: map[string]string{}, ratings: map[string]string{}}
	karakeepServer, youtubeServer := httptest.NewServer(k), httptest.NewServer(y)
	t.Cleanup(karakeepServer.Close)
	t.Cleanup(youtubeServer.Close)
	real := youtubeAPI
	youtubeAPI = youtubeServer.URL
	t.Cleanup(func() { youtubeAPI = real })
	if err := store.setSetting(t.Context(), "youtube-token", `{"access_token":"token"}`); err != nil {
		t.Fatal(err)
	}
	if err := store.setSetting(t.Context(), "youtube-playlist", "behind-later"); err != nil {
		t.Fatal(err)
	}
	return listsTest{t, &app{karakeep: newKarakeep(karakeepServer.Client(), "key", karakeepServer.URL), store: store, youtube: newYouTube("", "", "", store)}, k, y}
}

func (t listsTest) sync(wantError bool) {
	t.Helper()
	var read time.Time
	k := t.app.syncLists(t.Context(), "karakeep", karakeepLists{t.app}, &read)
	read = time.Time{}
	y := t.app.syncLists(t.Context(), "youtube", playlists{t.app}, &read)
	if (k != nil) != wantError || (y != nil) != wantError {
		t.Fatalf("got %v and %v", k, y)
	}
	if err := t.app.syncBookmarks(t.Context()); (err != nil) != wantError {
		t.Fatalf("got %v", err)
	}
}

func (t listsTest) list(title string) list {
	t.Helper()
	lists, err := t.app.store.lists(t.Context(), "title = ?", title)
	if err != nil || len(lists) != 1 {
		t.Fatalf("got %v, %v", lists, err)
	}
	return lists[0]
}

func (t listsTest) post(path string, form url.Values) int {
	request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response := httptest.NewRecorder()
	t.app.handler().ServeHTTP(response, request)
	return response.Code
}

// press adds the story to its list and the video to its playlist, or removes them.
func (t listsTest) press(name string) {
	t.Helper()
	for id, service := range map[string]string{"1": "karakeep", "2": "youtube"} {
		lists, err := t.app.store.lists(t.Context(), "service = ? AND title = 'mine'", service)
		if err != nil {
			t.Fatal(err)
		}
		if code := t.post("/item/"+id+"/lists", url.Values{name: {itoa(lists[0].ID)}}); code != http.StatusSeeOther {
			t.Fatalf("got %d", code)
		}
	}
}

// expect checks how many entries each service holds, and that the pages agree.
func (t listsTest) expect(entries int) {
	t.Helper()
	if len(t.karakeep.lists["mine"]) != entries || len(t.youtube.entries) != entries {
		t.Errorf("got %v and %v", t.karakeep.lists, t.youtube.entries)
	}
	t.expectShown(entries)
}

func (t listsTest) expectShown(entries int) {
	t.Helper()
	lists, err := t.app.store.lists(t.Context(), "title = 'mine'")
	if err != nil || len(lists) != 2 || lists[0].Count != entries || lists[1].Count != entries {
		t.Errorf("got %+v, %v", lists, err)
	}
}

func TestListsAddAndRemove(t *testing.T) {
	l := testLists(t)
	l.sync(false)
	l.press("add")
	l.expectShown(1)
	l.sync(false)
	l.expect(1)
	if i, _ := l.app.store.item(t.Context(), 1); i.Bookmarked == 0 || !i.Listed || len(l.karakeep.bookmarks) != 1 {
		t.Errorf("got %+v and %v", i, l.karakeep.bookmarks)
	}
	l.press("remove")
	l.expectShown(0)
	l.sync(false)
	l.expect(0)
	if len(l.karakeep.bookmarks) != 1 {
		t.Error("removing it from a list deleted the bookmark")
	}
	if len(l.youtube.changes) != 2 {
		t.Errorf("asked YouTube for %v", l.youtube.changes)
	}
}

func TestListsAddThenRemoveQuickly(t *testing.T) {
	t.Run("before it is sent", func(t *testing.T) {
		l := testLists(t)
		l.sync(false)
		l.press("add")
		l.press("remove")
		l.sync(false)
		l.expect(0)
		if len(l.youtube.changes) != 0 {
			t.Errorf("asked YouTube for %v", l.youtube.changes)
		}
	})
	t.Run("while it is being sent", func(t *testing.T) {
		l := testLists(t)
		l.sync(false)
		l.press("add")
		l.youtube.added = func() { l.press("remove") }
		l.sync(false)
		l.expectShown(0)
		l.sync(false)
		l.expect(0)
	})
}

func TestListsKeepWhatWasPutThereElsewhere(t *testing.T) {
	l := testLists(t)
	l.sync(false)
	l.karakeep.bookmarks["old"], l.karakeep.lists["mine"] = "https://example.com/story", []string{"old"}
	l.youtube.entries["first"] = "video"

	// The pages don't show it yet, so adding and undoing that changes nothing there.
	l.press("add")
	l.press("remove")
	l.sync(false)
	l.expect(1)
	l.press("add")
	l.sync(false)
	l.expect(1)
	if len(l.youtube.changes) != 0 {
		t.Errorf("asked YouTube for %v", l.youtube.changes)
	}

	// Removing it once it is shown takes out every copy, and nothing else.
	l.youtube.entries["again"], l.youtube.entries["other"] = "video", "another"
	l.karakeep.bookmarks["other"], l.karakeep.lists["mine"] = "https://example.com/other", []string{"old", "other"}
	l.press("remove")
	l.sync(false)
	l.expect(1)
	if l.youtube.entries["other"] == "" || !slices.Equal(l.karakeep.lists["mine"], []string{"other"}) || len(l.karakeep.bookmarks) != 2 {
		t.Errorf("got %v and %v", l.youtube.entries, l.karakeep.lists)
	}
	response := httptest.NewRecorder()
	l.app.handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/playlist?list=mine", nil))
	if page := response.Body.String(); strings.Count(page, "<article") != 1 || !strings.Contains(page, `value="https://www.youtube.com/watch?v=another">Remove`) {
		t.Errorf("got %s", page)
	}
}

func TestListsWaitWhileAServiceIsDown(t *testing.T) {
	l := testLists(t)
	l.sync(false)
	l.karakeep.down, l.youtube.down = true, true
	l.press("add")
	l.post("/lists", url.Values{"service": {"karakeep"}, "title": {"New"}})
	l.sync(true)
	l.expectShown(1)
	l.karakeep.down, l.youtube.down = false, false
	l.sync(false)
	l.expect(1)
	if _, made := l.karakeep.lists["New"]; !made || l.list("New").Remote != "New" {
		t.Errorf("got %v", l.karakeep.lists)
	}
}

func TestListsThatCannotBeChanged(t *testing.T) {
	l := testLists(t)
	l.sync(false)
	for _, title := range []string{"smart", "shared"} {
		if code := l.post("/item/1/lists", url.Values{"add": {itoa(l.list(title).ID)}}); code != http.StatusNotFound {
			t.Errorf("%s: got %d", title, code)
		}
	}
	if name := l.list("nested").Name(); name != "mine / nested" {
		t.Errorf("got %q", name)
	}
	if lists, _ := l.app.store.lists(t.Context(), "title = 'behind-later'"); len(lists) != 0 {
		t.Error("Later's playlist can be changed")
	}
	response := httptest.NewRecorder()
	l.app.handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/", nil))
	if page := response.Body.String(); !strings.Contains(page, `title="mine / nested" >nested</button>`) || strings.Contains(page, ">smart</button>") {
		t.Error("the menu has the wrong lists")
	}
}

func TestBookmarkStaysWhileAListHoldsIt(t *testing.T) {
	l := testLists(t)
	l.sync(false)
	l.press("add")
	l.sync(false)
	l.post("/item/1/bookmark", url.Values{"value": {"0"}})
	l.sync(false)
	l.expect(1)
	if i, _ := l.app.store.item(t.Context(), 1); i.Bookmarked != 0 || len(l.karakeep.bookmarks) != 1 {
		t.Errorf("got %+v and %v", i, l.karakeep.bookmarks)
	}
}

func TestListLabelsAndOrder(t *testing.T) {
	l := testLists(t)
	for _, made := range []struct {
		parents, title string
		filled         bool
	}{{"", "Reading", true}, {"Imported / ", "Reading", true}, {"Imported / Bar / ", "Old", true}, {"A / Same / ", "Twin", true}, {"B / Same / ", "Twin", true}, {"", "Empty", false}} {
		var id int64
		if err := l.app.store.db.QueryRowContext(t.Context(), `INSERT INTO lists (service, remote_id, parents, title) VALUES ('karakeep', 'made', ?, ?) RETURNING id`, made.parents, made.title).Scan(&id); err != nil {
			t.Fatal(err)
		}
		if made.filled {
			if err := l.app.store.fill(t.Context(), id, -1, []entry{{Key: "one", URL: "https://example.com/one", Title: "One"}}); err != nil {
				t.Fatal(err)
			}
		}
	}
	lists, err := l.app.lists(t.Context())
	var labels []string
	for _, each := range lists {
		labels = append(labels, each.Label)
	}
	if want := []string{"A / Same / Twin", "B / Same / Twin", "Imported / Reading", "Old", "Reading", "Empty"}; err != nil || !slices.Equal(labels, want) {
		t.Errorf("got %q, %v", labels, err)
	}
}

func TestBookmarkedShowsWhatListsHold(t *testing.T) {
	l := testLists(t)
	l.sync(false)
	now := time.Now()
	fill := func(title string, entries ...entry) int64 {
		t.Helper()
		lists, err := l.app.store.lists(t.Context(), "service = 'karakeep' AND title = ?", title)
		if err == nil {
			err = l.app.store.fill(t.Context(), lists[0].ID, -1, entries)
		}
		if err != nil {
			t.Fatal(err)
		}
		return lists[0].ID
	}
	story := entry{Key: "story", URL: "https://example.com/story", Title: "Its Karakeep title", At: now.Add(-2 * time.Hour)}
	away := entry{Key: "away", URL: "https://example.com/away", Title: "Away", At: now.Add(-time.Hour)}
	old := entry{Key: "old", URL: "https://example.com/old", Title: "Old", At: now.Add(-3 * time.Hour)}
	mine := fill("mine", old, story, away)
	fill("smart", away, story)
	expect := func(want ...string) {
		t.Helper()
		items, err := l.app.bookmarked(t.Context())
		var titles []string
		for _, i := range items {
			titles = append(titles, i.Title)
		}
		if err != nil || !slices.Equal(titles, want) {
			t.Errorf("got %q, %v", titles, err)
		}
	}
	expect("Away", "A story", "Old")
	l.post("/item/1/bookmark", url.Values{"value": {"1"}})
	l.post("/item/2/bookmark", url.Values{"value": {"1"}})
	l.post("/lists/"+itoa(mine), url.Values{"remove": {old.URL}})
	items, _ := l.app.bookmarked(t.Context())
	if len(items) != 3 || items[2].Title != "Away" {
		t.Errorf("got %+v", items)
	}
	l.post("/item/1/bookmark", url.Values{"value": {"0"}})
	expect("A video", "Away", "A story")
}

func TestNestedListsAreMerged(t *testing.T) {
	l := testLists(t)
	l.karakeep.bookmarks = map[string]string{"both": "https://example.com/both", "one": "https://example.com/one"}
	l.karakeep.lists["nested"], l.karakeep.lists["deeper"] = []string{"both"}, []string{"one", "both"}
	l.sync(false)
	lists, err := l.app.store.lists(t.Context(), "service = 'karakeep' AND title = 'mine'")
	if err != nil || len(lists) != 1 || lists[0].Count != 2 || !lists[0].Nests {
		t.Fatalf("got %+v, %v", lists, err)
	}
	mine := lists[0]
	shown := func(want ...string) {
		t.Helper()
		items, err := l.app.contents(t.Context(), mine)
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
	if got := l.find("both", itoa(mine.ID)); len(got) != 1 {
		t.Errorf("search found %q", got)
	}
	// The parent keeps its nested lists after a new name, before Karakeep has it.
	if code := l.post("/lists/"+itoa(mine.ID), url.Values{"title": {"renamed"}}); code != http.StatusSeeOther {
		t.Fatalf("got %d", code)
	}
	shown("both", "one")
	if code := l.post("/lists/"+itoa(mine.ID), url.Values{"remove": {"https://example.com/one"}}); code != http.StatusSeeOther {
		t.Fatalf("got %d", code)
	}
	shown("both")
	if err := l.app.sendChanges(t.Context(), "karakeep", karakeepLists{l.app}); err == nil {
		t.Error("the fake has no renaming, so this should fail")
	}
	if !slices.Equal(l.karakeep.lists["deeper"], []string{"both"}) || !slices.Equal(l.karakeep.lists["nested"], []string{"both"}) {
		t.Errorf("got %v", l.karakeep.lists)
	}
}

func TestMovingBetweenLists(t *testing.T) {
	l := testLists(t)
	l.karakeep.bookmarks = map[string]string{"away": "https://example.com/away"}
	l.karakeep.lists = map[string][]string{"mine": {"away"}, "other": nil}
	l.sync(false)
	from, err := l.app.store.lists(t.Context(), "service = 'karakeep' AND title = 'mine'")
	if err != nil || len(from) != 1 {
		t.Fatalf("got %v, %v", from, err)
	}
	to := l.list("other")
	move := func(from, to list) {
		t.Helper()
		if code := l.post("/item/0/move", url.Values{"url": {"https://example.com/away"}, "from": {itoa(from.ID)}, "to": {itoa(to.ID)}}); code != http.StatusSeeOther {
			t.Fatalf("got %d", code)
		}
	}
	expect := func(when string, mine, other int) {
		t.Helper()
		if len(l.karakeep.lists["mine"]) != mine || len(l.karakeep.lists["other"]) != other || len(l.karakeep.bookmarks) != 1 {
			t.Errorf("%s: got %v and %v", when, l.karakeep.lists, l.karakeep.bookmarks)
		}
	}
	l.karakeep.refuses = "other"
	move(from[0], to)
	if items, err := l.app.contents(t.Context(), to); err != nil || len(items) != 1 || items[0].Source != "link" || items[0].Title != "away" {
		t.Errorf("the new list shows %+v, %v", items, err)
	}
	for range 2 {
		var read time.Time
		if err := l.app.syncLists(t.Context(), "karakeep", karakeepLists{l.app}, &read); err == nil {
			t.Error("the refusal was lost")
		}
		expect("refused", 1, 0)
	}
	l.karakeep.refuses = ""
	l.sync(false) // Adds it there,
	l.sync(false) // then takes it out here.
	expect("moved", 0, 1)

	// Moving it on and back before a sync leaves it where it was.
	move(to, from[0])
	move(from[0], to)
	l.sync(false)
	l.sync(false)
	expect("moved back", 0, 1)

	var created bool
	if err := l.app.store.db.QueryRowContext(t.Context(), `SELECT MAX(created) FROM bookmarks`).Scan(&created); err != nil || created {
		t.Errorf("counts as created here: %v, %v", created, err)
	}
}
