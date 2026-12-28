package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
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
		if slices.Contains(k.deleted, added.Name) {
			added.Name += " again"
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
				if _, kept := k.lists["mine"]; kept {
					l["parentId"] = "mine"
				}
			case "deeper":
				l["parentId"] = "nested"
			}
			lists = append(lists, l)
		}
		json.NewEncoder(w).Encode(map[string]any{"lists": lists})
	case len(path) == 2 && r.Method == http.MethodDelete && path[1] != k.refuses:
		if _, held := k.lists[path[1]]; !held {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		delete(k.lists, path[1])
		k.deleted = append(k.deleted, path[1])
		w.WriteHeader(http.StatusNoContent)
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
	case len(path) == 4 && r.Method == http.MethodDelete && slices.Contains(k.lists[path[1]], path[3]):
		k.lists[path[1]] = slices.DeleteFunc(k.lists[path[1]], func(id string) bool { return id == path[3] })
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusBadRequest)
	}
}

// testYouTube holds one playlist's entries, by their IDs, and the changes asked of it.
type testYouTube struct {
	holders map[string]string // The playlist of each entry, or nil when they are in every playlist.
	others  []string          // More playlists.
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
	within := func(id, playlist string) bool { return y.holders == nil || playlist == "" || y.holders[id] == playlist }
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
			Snippet struct {
				PlaylistID string
				ResourceID struct{ VideoID string }
			}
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
		if y.holders != nil {
			y.holders[id] = added.Snippet.PlaylistID
		}
		if y.added != nil {
			y.added()
		}
		json.NewEncoder(w).Encode(map[string]string{"id": id})
		return
	case r.Method == http.MethodDelete && r.URL.Path == "/playlists":
		y.others = slices.DeleteFunc(y.others, func(id string) bool { return id == r.FormValue("id") })
		w.WriteHeader(http.StatusNoContent)
		return
	case r.Method == http.MethodDelete:
		if y.entries[r.FormValue("id")] == "" {
			w.WriteHeader(http.StatusNotFound)
		}
		delete(y.entries, r.FormValue("id"))
		return
	case r.URL.Path == "/playlists":
		for _, id := range append([]string{"behind-later", "mine"}, y.others...) {
			size := 0
			for entry := range y.entries {
				if within(entry, id) {
					size++
				}
			}
			items = append(items, map[string]any{"id": id, "snippet": map[string]string{"title": id}, "contentDetails": map[string]int{"itemCount": size}})
		}
	default:
		for id, video := range y.entries {
			if want := r.FormValue("videoId"); within(id, r.FormValue("playlistId")) && (want == "" || want == video) && (r.FormValue("id") == "" || slices.Contains(strings.Split(r.FormValue("id"), ","), id)) {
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
	if page := l.page("/playlist?list=mine"); strings.Count(page, "<article") != 1 || !strings.Contains(page, `value="https://www.youtube.com/watch?v=another"`) {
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
	if code := l.post("/item/1/bookmark", url.Values{"value": {"0"}}); code != http.StatusConflict {
		t.Errorf("got %d", code)
	}
	l.sync(false)
	l.expect(1)
	if i, _ := l.app.store.item(t.Context(), 1); i.Bookmarked == 0 || len(l.karakeep.bookmarks) != 1 {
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
	l.post("/item/0/lists", url.Values{"remove": {itoa(mine)}, "url": {old.URL}})
	items, _ := l.app.bookmarked(t.Context())
	if len(items) != 3 || items[2].Title != "Away" {
		t.Errorf("got %+v", items)
	}
	l.post("/item/1/bookmark", url.Values{"value": {"0"}}) // A list holds it.
	expect("A video", "A story", "Away")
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
	if code := l.post("/lists/"+itoa(mine.ID)+"/rename", url.Values{"title": {"renamed"}}); code != http.StatusSeeOther {
		t.Fatalf("got %d", code)
	}
	shown("both", "one")
	if code := l.post("/item/0/lists", url.Values{"remove": {itoa(l.list("deeper").ID)}, "url": {"https://example.com/one"}}); code != http.StatusSeeOther {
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

// readShelf runs after once the lists are read, as if that happened while they were on their way.
type readShelf struct {
	shelf
	after func()
}

func (s readShelf) lists(ctx context.Context) ([]list, error) {
	lists, err := s.shelf.lists(ctx)
	s.after()
	return lists, err
}

func (t listsTest) listOf(service, title string) list {
	t.Helper()
	lists, err := t.app.store.lists(t.Context(), "service = ? AND title = ?", service, title)
	if err != nil || len(lists) != 1 {
		t.Fatalf("got %v, %v", lists, err)
	}
	return lists[0]
}

func (t listsTest) count(query string) (n int) {
	t.Helper()
	if err := t.app.store.db.QueryRow(query).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestDeletingAList(t *testing.T) {
	for service, title := range map[string]string{"karakeep": "mine", "youtube": "other"} {
		t.Run(service, func(t *testing.T) {
			l := testLists(t)
			l.karakeep.bookmarks["one"], l.karakeep.lists["mine"], l.karakeep.lists["other"] = "https://example.com/one", []string{"one"}, nil
			l.youtube.holders, l.youtube.others = map[string]string{"first": "other"}, []string{"other"}
			l.youtube.entries["first"] = "one"
			l.sync(false)
			doomed := l.listOf(service, title)
			path := "/lists/" + itoa(doomed.ID) + "/delete"
			if page := l.page(path); !strings.Contains(page, "Delete "+title+"?") {
				t.Errorf("got %s", page)
			}
			items := map[string]string{"karakeep": "1", "youtube": "2"}
			if code := l.post("/item/"+items[service]+"/lists", url.Values{"add": {itoa(doomed.ID)}}); code != http.StatusSeeOther {
				t.Fatalf("got %d", code)
			}

			l.karakeep.refuses, l.youtube.spent = title, true
			if code := l.post(path, nil); code != http.StatusBadGateway || l.listOf(service, title).Count != 2 {
				t.Errorf("refusing gave %d", code)
			}
			l.karakeep.refuses, l.youtube.spent = "", false
			l.karakeep.down, l.youtube.down = true, true
			if code := l.post(path, nil); code != http.StatusBadGateway || l.listOf(service, title).Count != 2 {
				t.Errorf("being down gave %d", code)
			}
			l.karakeep.down, l.youtube.down = false, false

			// It goes while the lists are being read, and one with its name is made at once.
			if err := l.app.readLists(t.Context(), service, readShelf{l.app.shelf(service), func() {
				for range 2 {
					if code := l.post(path, nil); code != http.StatusSeeOther {
						t.Errorf("got %d", code)
					}
				}
				l.do(`INSERT INTO lists (id, service, title, remote_id) VALUES (`+newList+`, ?, ?, '')`, service, title)
			}}); err != nil && service == "karakeep" {
				t.Fatal(err)
			}
			if again := l.listOf(service, title); again.ID == doomed.ID || again.Count != 0 {
				t.Errorf("got %+v back", again)
			}
			if n := l.count(`SELECT (SELECT COUNT(*) FROM changes) + (SELECT COUNT(*) FROM entries JOIN deleted USING (list_id))`); n != 0 {
				t.Errorf("%d are left for it", n)
			}
			if len(l.karakeep.bookmarks) != 1 {
				t.Errorf("got %v", l.karakeep.bookmarks)
			}
			if service == "karakeep" {
				if nested := l.list("nested"); nested.Name() != "nested" && nested.Name() != "mine / nested" || len(nested.Above) != 1 {
					t.Errorf("got %+v", nested)
				}
				if _, kept := l.karakeep.lists["nested"]; !kept {
					t.Error("the nested list went too")
				}
			}
		})
	}
	l := testLists(t)
	l.sync(false)
	if code := l.post("/lists/"+itoa(l.list("shared").ID)+"/delete", nil); code != http.StatusNotFound || len(l.karakeep.lists) != 4 {
		t.Errorf("another's list gave %d", code)
	}
}

func TestDeletingAListEndsMovesToIt(t *testing.T) {
	l := testLists(t)
	l.karakeep.bookmarks["one"], l.karakeep.lists["mine"], l.karakeep.lists["other"] = "https://example.com/one", []string{"one"}, nil
	l.sync(false)
	mine, other := l.listOf("karakeep", "mine"), l.list("other")
	if code := l.post("/item/0/move", url.Values{"url": {"https://example.com/one"}, "from": {itoa(mine.ID)}, "to": {itoa(other.ID)}}); code != http.StatusSeeOther {
		t.Fatalf("got %d", code)
	}
	if code := l.post("/lists/"+itoa(other.ID)+"/delete", nil); code != http.StatusSeeOther {
		t.Fatalf("got %d", code)
	}
	l.sync(false)
	l.sync(false)
	if len(l.karakeep.lists["mine"]) != 1 || l.listOf("karakeep", "mine").Count != 1 {
		t.Errorf("got %v", l.karakeep.lists)
	}
}

func TestMovingBetweenPlaylists(t *testing.T) {
	l := testLists(t)
	l.youtube.holders, l.youtube.others = map[string]string{"first": "mine"}, []string{"other"}
	l.youtube.entries["first"] = "video"
	l.sync(false)
	mine, other := l.listOf("youtube", "mine"), l.listOf("youtube", "other")
	move := func() {
		t.Helper()
		if code := l.post("/item/2/move", url.Values{"from": {itoa(mine.ID)}, "to": {itoa(other.ID)}}); code != http.StatusSeeOther {
			t.Fatalf("got %d", code)
		}
		l.sync(false)
		l.sync(false)
	}
	l.youtube.refuses = map[string]string{"video": "videoNotFound"}
	move()
	if !maps.Equal(l.youtube.holders, map[string]string{"first": "mine"}) || l.listOf("youtube", "mine").Count != 1 {
		t.Errorf("a refused video is in %v", l.youtube.holders)
	}
	l.youtube.refuses = nil
	move()
	if len(l.youtube.entries) != 1 || l.youtube.entries["first"] != "" || l.listOf("youtube", "mine").Count != 0 || l.listOf("youtube", "other").Count != 1 {
		t.Errorf("got %v", l.youtube.entries)
	}
	if want := []string{"POST /playlistItems", "POST /playlistItems", "DELETE /playlistItems"}; !slices.Equal(l.youtube.changes, want) {
		t.Errorf("asked YouTube for %v", l.youtube.changes)
	}
}

func TestMovingFromLaterToAPlaylist(t *testing.T) {
	l, m := testSync(t)
	l.youtube.holders = map[string]string{}
	l.sync(false)
	l.feeds(false)
	l.tell("/item/2/watch", "later")
	l.syncLater(false, 1)
	round := func(changes int) {
		t.Helper()
		l.sync(false)
		l.app.youtube.later.at = time.Time{}
		if err := l.app.readLater(t.Context()); err != nil {
			t.Fatal(err)
		}
		l.syncLater(false, changes)
		l.feeds(false)
	}
	move := func() {
		t.Helper()
		if code := l.post("/item/2/move", url.Values{"from": {"0"}, "to": {itoa(l.listOf("youtube", "mine").ID)}}); code != http.StatusSeeOther {
			t.Fatalf("got %d", code)
		}
	}
	sent := m.changes
	l.youtube.refuses = map[string]string{"video": "videoNotFound"}
	move()
	if page := l.page("/later/playlist"); strings.Contains(page, "<article") {
		t.Error("still shown in Later's own playlist")
	}
	round(2)
	if l.item(2).Watch != "later" || !m.entries[2].starred || m.changes != sent || !strings.Contains(l.page("/later/playlist"), "<article") {
		t.Errorf("a refused video left Later: %+v", l.item(2))
	}

	// Pressing Later again meanwhile keeps it there.
	l.youtube.refuses = nil
	move()
	l.later("2", "later")
	round(3)
	if l.item(2).Watch != "later" || len(l.youtube.entries) != 2 {
		t.Errorf("got %+v and %v", l.item(2), l.youtube.entries)
	}

	sent = m.changes
	move()
	round(4)
	for range 2 {
		l.do(`UPDATE synced SET sent = 0`)
		round(4)
	}
	if l.item(2).Watch != "" || len(l.youtube.entries) != 1 || m.entries[2].starred || m.changes != sent+1 {
		t.Errorf("got %+v and %v after %d changes in Miniflux", l.item(2), l.youtube.holders, m.changes-sent)
	}
	if page := l.page("/later"); strings.Count(page, "<article") != 1 {
		t.Errorf("got %s", page)
	}
}

func TestEntriesBecomeItemsOncePressed(t *testing.T) {
	l := testLists(t)
	l.karakeep.bookmarks["one"], l.karakeep.lists["mine"] = "https://example.com/one", []string{"one"}
	l.youtube.entries["first"] = "elsewhere"
	l.sync(false)
	l.later("2", "later")
	page := l.page("/later")
	if strings.Count(page, "<article") != 2 || strings.Count(page, `action="/item/0/`) != 4 || strings.Contains(page, `>Move<`) {
		t.Errorf("got %s", page)
	}
	l.page("/bookmarked")
	if n := l.count(`SELECT COUNT(*) FROM items`); n != 2 {
		t.Errorf("showing them made %d items", n)
	}
	video := url.Values{"source": {"youtube"}, "url": {videoURL("elsewhere")}}
	for path, value := range map[string]string{"/item/0/rating": "1", "/item/0/watch": "watched"} {
		video.Set("value", value)
		if code := l.post(path, video); code != http.StatusSeeOther {
			t.Errorf("%s gave %d", path, code)
		}
	}
	if code := l.post("/item/0/rating", url.Values{"source": {"feed"}, "url": {"https://example.com/one"}, "value": {"-1"}}); code != http.StatusSeeOther {
		t.Errorf("got %d", code)
	}
	if i := l.item(3); i.Rating*i.Rating != 1 || l.item(4).Rating*l.item(4).Rating != 1 || l.count(`SELECT COUNT(*) FROM items WHERE watch = 'watched' AND source = 'youtube'`) != 1 {
		t.Errorf("got %+v and %+v", i, l.item(4))
	}
	if code := l.post("/item/0/rating", url.Values{"url": {"https://example.com/unknown"}, "value": {"1"}}); code != http.StatusNotFound {
		t.Errorf("an unknown address gave %d", code)
	}
}

func TestPlaylistKeepsItsOrder(t *testing.T) {
	l := testLists(t)
	l.sync(false)
	mine := l.listOf("youtube", "mine")
	var entries []entry
	for n, name := range []string{"middle", "newest", "oldest"} { // In the order set on YouTube.
		at := time.Now().Add(-time.Duration([]int{2, 1, 3}[n]) * time.Hour)
		entries = append(entries, entry{Key: name, URL: videoURL(name), Title: name, At: at})
	}
	if err := l.app.store.fill(t.Context(), mine.ID, 3, entries); err != nil {
		t.Fatal(err)
	}
	expect := func(path string, want ...string) {
		t.Helper()
		var got []string
		for _, found := range cardTitle.FindAllStringSubmatch(l.page(path), -1) {
			got = append(got, found[1])
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: got %q", path, got)
		}
	}
	expect("/playlist?list=mine", "middle", "newest", "oldest")
	expect("/playlist?list=mine&sort=new", "newest", "middle", "oldest")
	expect("/playlist?list=mine&sort=old", "oldest", "middle", "newest")
	expect("/later", "newest", "middle", "oldest")
	l.post("/item/2/lists", url.Values{"add": {itoa(mine.ID)}})
	expect("/playlist?list=mine", "A video", "middle", "newest", "oldest") // Just added.
}
