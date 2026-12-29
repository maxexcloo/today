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
	"github.com/maxexcloo/today/internal/web"
)

const likeOn = `value="0" data-on="1" aria-pressed="true" title="Like"`

func TestSavingLikes(t *testing.T) {
	for name, save := range map[string]func(l *apptest.Test){
		"Save":     func(l *apptest.Test) { l.Mark("1") },
		"Add Link": func(l *apptest.Test) { l.Presses("/save", url.Values{"url": {"https://example.com/story"}}) },
		"Add Link to a list": func(l *apptest.Test) {
			l.Presses("/save", url.Values{"url": {"https://example.com/story"}, "list": {apptest.Itoa(l.ListOf("karakeep", "mine").ID)}})
		},
		"a Karakeep list": func(l *apptest.Test) {
			l.Presses("/item/1/lists", url.Values{"add": {apptest.Itoa(l.ListOf("karakeep", "mine").ID)}})
		},
	} {
		for _, before := range []string{"-1", "0", "1"} {
			t.Run(name+" when rated "+before, func(t *testing.T) {
				l := apptest.WithPages(t)
				l.Presses("/item/1/rating", url.Values{"value": {before}})
				save(l)
				l.Rated(1, 1)
				l.Rated(2, 0)
				if l.Item(1).Bookmarked == 0 || !strings.Contains(l.Page("/hn"), likeOn) {
					t.Errorf("got %+v", l.Item(1))
				}
				l.Unrated()
			})
		}
	}
}

func TestSavingAnEntryThatIsNoItemLikesIt(t *testing.T) {
	l, _ := apptest.WithKept(t)
	l.Karakeep.Bookmarks["away"] = "https://example.com/away"
	l.SyncAll(false)
	l.Presses("/item/0/lists", url.Values{"add": {apptest.Itoa(l.ListOf("karakeep", "mine").ID)}, "source": {"feed"}, "url": {"https://example.com/away"}})
	if n := l.Count(`SELECT COUNT(*) FROM items WHERE rating = 1 AND url = 'https://example.com/away'`); n != 1 {
		t.Errorf("%d are liked", n)
	}
}

func TestBookmarksStartLiked(t *testing.T) {
	const away = "https://example.com/away"
	likes := regexp.MustCompile(`data-on="1" aria-pressed="(true|false)" title="Like"`)
	for _, test := range []struct {
		name, path string
		form       url.Values
		want       int
	}{
		{"Like off", "/item/0/rating", url.Values{"value": {"0"}}, 0},
		{"Dislike", "/item/0/rating", url.Values{"value": {"-1"}}, -1},
		{"a list", "/item/0/lists", url.Values{"add": {"mine"}}, 1},
		{"Save off", "/item/0/save", url.Values{"value": {"0"}}, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			l, _ := apptest.WithKept(t)
			l.Karakeep.Bookmarks["away"], l.Karakeep.Lists["nested"] = away, []string{"entry"}
			l.SyncAll(false)
			for _, path := range []string{"/saved", "/search?q=example&in=saved", l.ListOf("karakeep", "nested").Address()} {
				found := likes.FindAllStringSubmatch(l.Page(path), -1)
				if len(found) == 0 || slices.ContainsFunc(found, func(each []string) bool { return each[1] != "true" }) {
					t.Errorf("%s: got %q", path, found)
				}
			}
			if n := l.Count(`SELECT COUNT(*) FROM items WHERE url = '` + away + `'`); n != 0 {
				t.Fatalf("showing it made %d items", n)
			}
			if test.form.Has("add") {
				test.form.Set("add", apptest.Itoa(l.ListOf("karakeep", "mine").ID))
			}
			test.form.Set("source", "feed")
			test.form.Set("url", away)
			l.Presses(test.path, test.form)
			for range 3 {
				if got := l.Count(`SELECT rating FROM items WHERE url = '` + away + `'`); got != test.want {
					t.Errorf("rated %d, want %d", got, test.want)
				}
				l.SyncAll(false)
			}
			l.Holds("away", test.name != "Save off")
		})
	}
}

func TestSyncedBookmarksAreLikedOnce(t *testing.T) {
	l, _ := apptest.WithKept(t)
	l.Rated(1, 1)
	l.Rated(2, 0)
	l.Rated(3, 1)
	rate := func(id, value string) {
		t.Helper()
		l.Presses("/item/"+id+"/rating", url.Values{"value": {value}})
	}
	// What the reader chose since stays, even once the bookmark is gone and back.
	rate("1", "0")
	rate("3", "-1")
	for _, there := range []bool{true, false, true} {
		delete(l.Karakeep.Bookmarks, "one")
		if there {
			l.Karakeep.Bookmarks["one"] = "https://example.com/story"
		}
		l.SyncAll(false)
		l.Rated(1, 0)
		l.Rated(3, -1)
	}

	// One kept before bookmarks were liked is liked the next time, as is a story that comes after its bookmark.
	l.Do(`UPDATE items SET rating = 0 WHERE id = 3`)
	l.SyncAll(false)
	l.Rated(3, 1)
	l.Karakeep.Bookmarks["later"] = "https://example.com/later"
	l.SyncAll(false)
	for _, want := range []int{1, 0} {
		i, err := l.Store.Keep(t.Context(), store.Item{Source: "hn", ExternalID: "9", Title: "A later story", URL: "https://example.com/later", At: time.Now()})
		if err != nil || i.Rating != want {
			t.Errorf("got %+v, %v, want it rated %d", i, err, want)
		}
		rate(apptest.Itoa(i.ID), "0")
	}

	// Taking the bookmark off leaves the like.
	l.Tell("/item/3/save", "0")
	l.SyncAll(false)
	l.Holds("entry", false)
	l.Rated(3, 1)
}

func TestStoriesSaveAtOnce(t *testing.T) {
	l, _ := apptest.WithKept(t)
	l.Web = map[string]string{"https://hn.algolia.com/api/v1/items/1": `{}`}
	mine, nested := apptest.Itoa(l.ListOf("karakeep", "mine").ID), apptest.Itoa(l.ListOf("karakeep", "nested").ID)
	save := regexp.MustCompile(`(?s)action="/item/1/save">\s*<button ([^>]*)>`)
	expect := func(want string) {
		t.Helper()
		for _, path := range []string{"/hn", "/saved", "/saved/hn", "/saved/karakeep", "/item?id=1", "/search?q=story", "/lists/" + mine} {
			for _, view := range []string{"cards", "list", "thumbnails"} {
				request := httptest.NewRequest(http.MethodGet, path, nil)
				request.AddCookie(&http.Cookie{Name: "view-hn", Value: view})
				request.AddCookie(&http.Cookie{Name: "view-saved", Value: view})
				response := httptest.NewRecorder()
				l.Handler().ServeHTTP(response, request)
				page := response.Body.String()
				where := path + " as " + view
				checkMarkup(t, where, page)
				_, main, _ := strings.Cut(page, "<main")
				found := save.FindAllStringSubmatch(page, -1)
				files := len(found) > 0 && (strings.HasPrefix(path, "/saved") || strings.HasPrefix(path, "/lists/"))
				for _, part := range []string{"lists-1", `action="/item/1/lists"`, `title="Add to List"`} {
					if strings.Contains(main, part) != files {
						t.Errorf("%s has %s: %t", where, part, !files)
					}
				}
				if (path == "/lists/"+mine || strings.HasPrefix(path, "/saved") && strings.Contains(want, `aria-pressed="false"`)) && len(found) == 0 {
					continue // It isn't there now.
				}
				if len(found) != 1 || strings.TrimSpace(found[0][1]) != want {
					t.Errorf("%s: got %q, want %q", where, found, want)
				}
			}
		}
	}
	const (
		off  = `name="value" value="1" data-on="1" aria-pressed="false" title="Save"`
		on   = `name="value" value="0" data-on="1" aria-pressed="true" title="Save"`
		held = `name="value" value="0" data-on="1" aria-pressed="true" title="Saved, as a Karakeep List Holds It" aria-label="Saved, as a Karakeep List Holds It" disabled`
	)
	expect(on)
	l.Presses("/item/1/lists", url.Values{"add": {nested}})
	expect(held)
	if code := l.Post("/item/1/save", url.Values{"value": {"0"}}); code != http.StatusConflict {
		t.Errorf("got %d", code)
	}
	l.Presses("/item/1/lists", url.Values{"remove": {nested}})
	expect(on)

	// Move still has every list, naming nested ones in full.
	l.Presses("/item/1/lists", url.Values{"add": {mine}})
	expect(held)
	if page := l.Page("/lists/" + mine); !strings.Contains(page, `name="to" value="`+nested+`" title="mine / nested">mine / nested</button>`) {
		t.Errorf("got %s", page)
	}
	l.Presses("/item/1/lists", url.Values{"remove": {mine}})

	l.Mark("0")
	page := l.Page("/hn")
	if found := save.FindStringSubmatch(page); len(found) != 2 || strings.TrimSpace(found[1]) != off {
		t.Errorf("got %q, want %q", found, off)
	}
}

func TestVideosAreNotSaved(t *testing.T) {
	l := apptest.WithLists(t)
	l.Sync(false)
	for path, form := range map[string]url.Values{"/item/2/save": {"value": {"1"}}, "/item/2/watch": {"value": {"watched"}}, "/item/1/watch": {"value": {"watched"}}} {
		if code := l.Post(path, form); code != http.StatusNotFound {
			t.Errorf("%s: got %d", path, code)
		}
	}
	l.Sync(false)
	l.Rated(2, 0)
	if i := l.Item(2); i.Bookmarked != 0 || i.Watch != "" || len(l.Karakeep.Bookmarks) != 0 {
		t.Errorf("got %+v and %v", i, l.Karakeep.Bookmarks)
	}

	// One saved or watched before that stays so, and can still be taken off or queued.
	l.Do(`INSERT INTO bookmarks (item_id, wanted, at) VALUES (2, 1, 1)`)
	l.Do(`UPDATE items SET watch = 'watched' WHERE id = 2`)
	page := l.Page("/youtube")
	checkMarkup(t, "/youtube", page)
	if strings.Contains(page, `/save"`) || strings.Contains(page, `data-on="later"`) || !strings.Contains(l.Page("/saved"), ">A video<") {
		t.Errorf("got %s", page)
	}
	l.Presses("/item/2/save", url.Values{"value": {"0"}})
	l.Watch("2", "later")
	if i := l.Item(2); i.Bookmarked != 0 || i.Watch != "later" {
		t.Errorf("got %+v", i)
	}
}

func TestBookmarkingAgainDoesNotLike(t *testing.T) {
	// One is bookmarked here, and another only in Karakeep.
	l, _ := apptest.WithKept(t)
	l.Presses("/item/1/rating", url.Values{"value": {"0"}})
	l.Mark("1")
	l.Rated(1, 0)
	l.Presses("/item/1/rating", url.Values{"value": {"-1"}})
	l.Mark("1")
	l.Rated(1, -1)
}

func TestTakingOutOfAListLeavesTheLike(t *testing.T) {
	l := apptest.WithLists(t)
	l.Sync(false)
	l.Press("add")
	l.Press("remove")
	l.Rated(1, 1)
	l.Rated(2, 1)
	l.Unrated()
	l.Mark("0")
	l.Rated(1, 1)
}

func TestWhatDoesNotLike(t *testing.T) {
	l := apptest.WithLists(t)
	l.Karakeep.Bookmarks["one"], l.Karakeep.Lists["mine"] = "https://example.com/story", []string{"one"}
	l.Sync(false)
	l.Presses("/item/1/rating", url.Values{"value": {"0"}})
	l.Watch("2", "later")
	l.Presses("/item/2/move", url.Values{"from": {"0"}, "to": {apptest.Itoa(l.ListOf("youtube", "mine").ID)}})
	l.Presses("/item/1/move", url.Values{"from": {apptest.Itoa(l.ListOf("karakeep", "mine").ID)}, "to": {apptest.Itoa(l.ListOf("karakeep", "nested").ID)}})
	l.Sync(false)
	l.Watch("2", "")
	if l.Item(1).Bookmarked == 0 || len(l.Karakeep.Lists["nested"]) != 1 {
		t.Errorf("got %+v and %v", l.Item(1), l.Karakeep.Lists)
	}
	l.Rated(1, 0)
	l.Rated(2, 1) // It moved to a playlist.
	l.Unrated()
}

func TestServicesLikeOnlyWhatIsSaved(t *testing.T) {
	l, m := apptest.WithKept(t)
	l.Feeds(false)
	l.Karakeep.Lists["mine"] = []string{"one"}
	l.YouTube.Entries["entry"] = "video"
	m.Change(2, func(e *apptest.Entry) { e.Starred = true })
	m.Change(3, func(e *apptest.Entry) { e.Starred = true })
	for range 2 {
		l.Feeds(false)
		l.Sync(false)
		l.SyncAll(false)
	}
	if l.Item(3).Bookmarked == 0 || l.Item(2).Watch != "later" || !l.Item(1).Listed {
		t.Errorf("got %+v, %+v and %+v", l.Item(1), l.Item(2), l.Item(3))
	}
	l.Rated(1, 1)
	l.Rated(2, 1)
	l.Rated(3, 1)
	l.Unrated()

	// Nor does sending a save again after its like was taken back.
	l.Karakeep.Down = true
	l.Presses("/save", url.Values{"url": {"https://example.com/new"}})
	l.Rated(4, 1)
	l.Presses("/item/4/rating", url.Values{"value": {"0"}})
	l.SyncAll(true)
	l.Karakeep.Down = false
	l.SyncAll(false)
	l.Rated(4, 0)
}

func TestSavingAndLikingHappenTogether(t *testing.T) {
	for _, refused := range []string{"UPDATE OF rating ON items", "INSERT ON changes"} {
		l := apptest.WithPages(t)
		mine := apptest.Itoa(l.ListOf("karakeep", "mine").ID)
		l.Do(`CREATE TRIGGER refused BEFORE ` + refused + ` BEGIN SELECT RAISE(ABORT, 'refused'); END`)
		forms := map[string]url.Values{"/item/1/lists": {"add": {mine}}, "/save": {"list": {mine}, "url": {"https://example.com/story"}}}
		if strings.Contains(refused, "rating") {
			forms["/item/1/save"] = url.Values{"value": {"1"}}
		}
		for path, form := range forms {
			if code := l.Post(path, form); code != http.StatusInternalServerError {
				t.Errorf("%s: got %d", path, code)
			}
			l.Rated(1, 0)
			if n := l.Count(`SELECT (SELECT COUNT(*) FROM bookmarks) + (SELECT COUNT(*) FROM changes) + (SELECT COUNT(*) FROM unsent)`); n != 0 || l.Item(1).Bookmarked != 0 {
				t.Errorf("%s: %d rows were kept", path, n)
			}
		}
	}
}

func TestSaveLinks(t *testing.T) {
	for _, test := range []struct {
		name, address string
		want          store.Item
		sent          string // The title Karakeep gets.
	}{
		{"a page", " https://example.com/page ", store.Item{Source: "link", Title: "A & page", URL: "https://example.com/page", Section: "example.com"}, "A & page"},
		{"a page that doesn't load", "https://example.com/gone", store.Item{Source: "link", Title: "https://example.com/gone", URL: "https://example.com/gone", Section: "example.com"}, ""},
		{"a story held here", "https://example.com/story", store.Item{Source: "hn", Title: "A story", URL: "https://example.com/story"}, "A story"},
		{"a thread", "http://news.ycombinator.com/item?id=70&p=2#71", store.Item{Source: "hn", Title: "An old story", URL: "https://example.com/old"}, "An old story"},
		{"a comment", "https://news.ycombinator.com/item?id=71", store.Item{Source: "link", Title: "https://news.ycombinator.com/item?id=71", URL: "https://news.ycombinator.com/item?id=71", Section: "news.ycombinator.com"}, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			l := apptest.WithPages(t)
			for range 2 {
				if code := l.Post("/save", url.Values{"url": {test.address}}); code != http.StatusSeeOther {
					t.Fatalf("got %d", code)
				}
				l.Sync(false)
			}
			items, err := l.Store.Saved(t.Context())
			if err != nil || len(items) != 1 {
				t.Fatalf("got %+v, %v", items, err)
			}
			got := items[0]
			if got.Source != test.want.Source || got.Title != test.want.Title || got.URL != test.want.URL || got.Section != test.want.Section {
				t.Errorf("got %+v", got)
			}
			if test.name == "a thread" && got.At.Unix() != 1200000000 {
				t.Errorf("dated %v", got.At)
			}
			if !slices.Equal(l.Karakeep.Titles, []string{test.sent}) || l.Karakeep.Bookmarks["new"] != test.want.URL {
				t.Errorf("sent %q and %v", l.Karakeep.Titles, l.Karakeep.Bookmarks)
			}
			if found := l.Find(store.Domain(got.URL), "saved"); len(found) != 1 {
				t.Errorf("search found %q", found)
			}
		})
	}
}

func TestSaveLinkIntoList(t *testing.T) {
	l := apptest.WithPages(t)
	mine, err := l.Lists(t.Context(), "service = 'karakeep' AND title = 'mine'")
	if err != nil || len(mine) != 1 {
		t.Fatalf("got %v, %v", mine, err)
	}
	if code := l.Post("/save", url.Values{"url": {"https://example.com/page"}, "list": {apptest.Itoa(mine[0].ID)}}); code != http.StatusSeeOther {
		t.Fatalf("got %d", code)
	}
	l.Sync(false)
	if len(l.Karakeep.Lists["mine"]) != 1 {
		t.Errorf("got %v", l.Karakeep.Lists)
	}
	if code := l.Post("/save", url.Values{"url": {"https://example.com/other"}, "list": {apptest.Itoa(l.List("smart").ID)}}); code != http.StatusNotFound {
		t.Errorf("a read-only list gave %d", code)
	}
}

func TestSaveRefusesBadAddresses(t *testing.T) {
	l := apptest.WithPages(t)
	for _, address := range []string{"", "example.com", "javascript:alert(1)", "ftp://example.com/file", "https://", "https://:80/"} {
		if code := l.Post("/save", url.Values{"url": {address}}); code != http.StatusBadRequest {
			t.Errorf("%q gave %d", address, code)
		}
	}
}

func TestSearchingAllOfHackerNewsStoresNothing(t *testing.T) {
	l := apptest.WithPages(t)
	if got := l.Find("story", web.AllHackerNews); !slices.Equal(got, []string{"A distant story", "A story", "Ask: a question"}) {
		t.Errorf("got %q", got)
	}
	if items, err := l.Items(t.Context(), "TRUE"); err != nil || len(items) != 2 {
		t.Errorf("holds %+v, %v", items, err)
	}
	// Other searches ask nobody.
	asked := len(l.Asked)
	if got := l.Find("story", ""); !slices.Equal(got, []string{"A story"}) || len(l.Asked) != asked {
		t.Errorf("got %q and asked for %q", got, l.Asked[asked:])
	}
}

func TestSavedIsSorted(t *testing.T) {
	l := apptest.WithPages(t)
	mine, err := l.Lists(t.Context(), "service = 'karakeep' AND title = 'mine'")
	if err != nil || len(mine) != 1 {
		t.Fatalf("got %v, %v", mine, err)
	}
	// They were added in this order, which isn't that of when they were posted.
	for n, title := range []string{"banana", "Cherry", "apple"} {
		i := store.Item{Source: "hn", ExternalID: title, Title: title, URL: "https://example.com/" + title, At: time.Now().Add(-time.Duration(n) * time.Hour)}
		if i, err = l.Store.Keep(t.Context(), i); err != nil {
			t.Fatal(err)
		}
		if err := l.Exec(t.Context(), `INSERT INTO bookmarks (item_id, wanted, at) VALUES (?, 1, ?)`, i.ID, (n+1)*1000); err != nil {
			t.Fatal(err)
		}
		if err := l.Exec(t.Context(), `INSERT INTO entries (list_id, key, url, title, section, at, position) VALUES (?, ?, ?, ?, '', ?, ?)`,
			mine[0].ID, title, i.URL, title, n+1, 3-n); err != nil {
			t.Fatal(err)
		}
	}
	for _, place := range []string{"/saved", "/lists/" + apptest.Itoa(mine[0].ID)} {
		for sort, want := range map[string][]string{
			"":      {"apple", "Cherry", "banana"},
			"old":   {"banana", "Cherry", "apple"},
			"title": {"apple", "banana", "Cherry"},
		} {
			response := httptest.NewRecorder()
			l.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, place+"?sort="+sort, nil))
			var got []string
			for _, found := range apptest.CardTitle.FindAllStringSubmatch(response.Body.String(), -1) {
				got = append(got, found[1])
			}
			if !slices.Equal(got, want) {
				t.Errorf("%s by %q: got %q", place, sort, got)
			}
		}
	}
}

func TestSavedThreadShowsItsComments(t *testing.T) {
	l := apptest.WithPages(t)
	const thread = "https://news.ycombinator.com/item?id=70"
	l.Web["https://hn.algolia.com/api/v1/items/70"] = `{"url":"https://example.com/old","children":[{"author":"someone","text":"A made-up reply"}]}`
	l.Karakeep.Bookmarks["thread"], l.Karakeep.Lists["mine"] = thread, []string{"thread"}
	l.Sync(false)
	l.Do(`UPDATE entries SET title = 'An old story | Hacker News'`)
	if page := l.Page("/saved"); !strings.Contains(page, `href="/item?id=70"`) || !strings.Contains(page, ">An old story</a>") {
		t.Errorf("got %s", page)
	}
	if n := l.Count(`SELECT COUNT(*) FROM items`); n != 2 {
		t.Errorf("listing it made %d items", n)
	}
	page := l.Page("/item?id=70")
	if !strings.Contains(page, "A made-up reply") || !strings.Contains(page, `<a href="https://example.com/old" target="_blank" rel="noopener noreferrer">An old story</a>`) || strings.Contains(page, "| Hacker News") {
		t.Errorf("got %s", page)
	}
	if i := l.Item(3); i.URL != thread || i.Title != "An old story | Hacker News" || !i.Read {
		t.Errorf("got %+v", i)
	}
	if page := l.Page("/item?id=7"); !strings.Contains(page, "Not Found") {
		t.Errorf("got %s", page)
	}
}

func TestThreadCanBeRatedBeforeItIsStored(t *testing.T) {
	l := apptest.WithPages(t)
	press := func(path, source, id, value string, want int) {
		t.Helper()
		form := url.Values{"source": {source}, "url": {"https://news.ycombinator.com/item?id=" + id}, "value": {value}}
		if code := l.Post("/item/0/"+path, form); code != want {
			t.Errorf("%s of %s from %q gave %d", path, id, source, code)
		}
	}
	press("rating", "", "70", "1", http.StatusNotFound)
	press("rating", "hn", "71", "1", http.StatusNotFound) // A comment.
	if n := l.Count(`SELECT COUNT(*) FROM items`); n != 2 {
		t.Errorf("those made %d items", n)
	}
	press("rating", "hn", "70", "1", http.StatusSeeOther)
	press("read", "hn", "70", "", http.StatusSeeOther)
	if i := l.Item(3); i.Source != "hn" || i.ExternalID != "70" || i.Title != "An old story" || i.At.Unix() != 1200000000 || i.Rating != 1 || !i.Read {
		t.Errorf("got %+v", i)
	}
	press("rating", "hn", "1", "-1", http.StatusSeeOther) // Already here.
	l.Rated(1, -1)
	if n := l.Count(`SELECT COUNT(*) FROM items`); n != 3 {
		t.Errorf("got %d items", n)
	}
}

func TestSkippingIsNotOpening(t *testing.T) {
	l := apptest.New(t)
	type update struct {
		EntryIDs []int64 `json:"entry_ids"`
		Status   string
	}
	updates := make(chan update, 10)
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		var u update
		json.NewDecoder(r.Body).Decode(&u)
		updates <- u
	}))
	defer server.Close()
	expect := func(status string, id int64) {
		t.Helper()
		select {
		case got := <-updates:
			if got.Status != status || !slices.Equal(got.EntryIDs, []int64{id}) {
				t.Errorf("told Miniflux %+v", got)
			}
		case <-time.After(5 * time.Second):
			t.Error("Miniflux wasn't told")
		}
	}
	posts := []store.Item{}
	for n := range 3 {
		posts = append(posts, store.Item{Source: "feed", ExternalID: fmt.Sprint(101 + n), Title: "An entry", At: time.Now()})
	}
	if err := l.Store.Save(t.Context(), posts...); err != nil {
		t.Fatal(err)
	}
	l.SetMiniflux(server.URL)
	handler := l.Handler()
	send := func(path string) {
		t.Helper()
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, path, nil))
		if response.Code != http.StatusSeeOther {
			t.Errorf("%s: got %d", path, response.Code)
		}
	}
	check := func(where string, want ...int64) {
		t.Helper()
		items, err := l.Items(t.Context(), where)
		if err != nil {
			t.Fatal(err)
		}
		var ids []int64
		for _, i := range items {
			ids = append(ids, i.ID)
		}
		slices.Sort(ids)
		if !slices.Equal(ids, want) {
			t.Errorf("%s: got %v, want %v", where, ids, want)
		}
	}

	send("/item/2/read")
	expect("read", 102)

	send("/item/3/skip")
	expect("read", 103)
	check("read = 1", 2, 3)
	check(apptest.Opened, 2)

	send("/item/3/unskip")
	expect("unread", 103)
	check("read = 1", 2)

	// Opening a story after skipping it counts, and leaves nothing to undo.
	send("/item/3/skip")
	expect("read", 103)
	send("/item/3/read")
	expect("read", 103)
	if err := l.Store.Save(t.Context(), posts...); err != nil {
		t.Fatal(err)
	}
	check(apptest.Opened, 2, 3)
	send("/item/3/unskip")
	expect("read", 103)
	check("read = 1", 2, 3)
}

func TestSavedShowsWhatListsHold(t *testing.T) {
	l := apptest.WithLists(t)
	l.Sync(false)
	now := time.Now()
	fill := func(title string, entries ...store.Entry) int64 {
		t.Helper()
		lists, err := l.Lists(t.Context(), "service = 'karakeep' AND title = ?", title)
		if err == nil {
			err = l.Store.Fill(t.Context(), lists[0].ID, -1, entries)
		}
		if err != nil {
			t.Fatal(err)
		}
		return lists[0].ID
	}
	story := store.Entry{Key: "story", URL: "https://example.com/story", Title: "Its Karakeep title", At: now.Add(-2 * time.Hour)}
	away := store.Entry{Key: "away", URL: "https://example.com/away", Title: "Away", At: now.Add(-time.Hour)}
	old := store.Entry{Key: "old", URL: "https://example.com/old", Title: "Old", At: now.Add(-3 * time.Hour)}
	mine := fill("mine", old, story, away)
	fill("smart", away, story)
	expect := func(want ...string) {
		t.Helper()
		items, err := l.Store.Saved(t.Context())
		var titles []string
		for _, i := range items {
			titles = append(titles, i.Title)
		}
		if err != nil || !slices.Equal(titles, want) {
			t.Errorf("got %q, %v", titles, err)
		}
	}
	expect("Away", "A story", "Old")
	l.Post("/item/1/save", url.Values{"value": {"1"}})
	l.Do(`INSERT INTO bookmarks (item_id, wanted, at) VALUES (2, 1, ?)`, time.Now().UnixMilli()) // Saved when videos could be.
	l.Post("/item/0/lists", url.Values{"remove": {apptest.Itoa(mine)}, "url": {old.URL}})
	items, _ := l.Store.Saved(t.Context())
	if len(items) != 3 || items[2].Title != "Away" {
		t.Errorf("got %+v", items)
	}
	l.Post("/item/1/save", url.Values{"value": {"0"}}) // A list holds it.
	expect("A video", "A story", "Away")
}

func TestEntriesBecomeItemsOncePressed(t *testing.T) {
	l := apptest.WithLists(t)
	l.Karakeep.Bookmarks["one"], l.Karakeep.Lists["mine"] = "https://example.com/one", []string{"one"}
	l.YouTube.Entries["first"] = "elsewhere"
	l.Sync(false)
	l.Watch("2", "later")
	page := l.Page("/queue")
	if strings.Count(page, "<article") != 2 || strings.Count(page, `action="/item/0/`) != 2 || strings.Contains(page, `>Move<`) {
		t.Errorf("got %s", page)
	}
	l.Page("/saved")
	if n := l.Count(`SELECT COUNT(*) FROM items`); n != 2 {
		t.Errorf("showing them made %d items", n)
	}
	video := url.Values{"source": {"youtube"}, "url": {store.VideoURL("elsewhere")}}
	for path, value := range map[string]string{"/item/0/rating": "1", "/item/0/watch": "later"} {
		video.Set("value", value)
		if code := l.Post(path, video); code != http.StatusSeeOther {
			t.Errorf("%s gave %d", path, code)
		}
	}
	if code := l.Post("/item/0/rating", url.Values{"source": {"feed"}, "url": {"https://example.com/one"}, "value": {"-1"}}); code != http.StatusSeeOther {
		t.Errorf("got %d", code)
	}
	if i := l.Item(3); i.Rating*i.Rating != 1 || l.Item(4).Rating*l.Item(4).Rating != 1 || l.Count(`SELECT COUNT(*) FROM items WHERE watch = 'later' AND source = 'youtube'`) != 2 {
		t.Errorf("got %+v and %+v", i, l.Item(4))
	}
	if code := l.Post("/item/0/rating", url.Values{"url": {"https://example.com/unknown"}, "value": {"1"}}); code != http.StatusNotFound {
		t.Errorf("an unknown address gave %d", code)
	}
}

func TestPlaylistKeepsItsOrder(t *testing.T) {
	l := apptest.WithLists(t)
	l.Sync(false)
	mine := l.ListOf("youtube", "mine")
	var entries []store.Entry
	for n, name := range []string{"middle", "newest", "oldest"} { // In the order set on YouTube.
		at := time.Now().Add(-time.Duration([]int{2, 1, 3}[n]) * time.Hour)
		entries = append(entries, store.Entry{Key: name, URL: store.VideoURL(name), Title: name, At: at})
	}
	if err := l.Store.Fill(t.Context(), mine.ID, 3, entries); err != nil {
		t.Fatal(err)
	}
	expect := func(path string, want ...string) {
		t.Helper()
		var got []string
		for _, found := range apptest.CardTitle.FindAllStringSubmatch(l.Page(path), -1) {
			got = append(got, found[1])
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: got %q", path, got)
		}
	}
	expect("/playlist?list=mine", "middle", "newest", "oldest")
	expect("/playlist?list=mine&sort=new", "newest", "middle", "oldest")
	expect("/playlist?list=mine&sort=old", "oldest", "middle", "newest")
	expect("/queue", "newest", "middle", "oldest")
	l.Post("/item/2/lists", url.Values{"add": {apptest.Itoa(mine.ID)}})
	expect("/playlist?list=mine", "A video", "middle", "newest", "oldest") // Just added.
}
