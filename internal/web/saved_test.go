package web_test

import (
	"html"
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

const (
	savedPost   = "https://www.reddit.com/r/example/comments/away/a_post/"
	savedRedlib = "https://redlib.example/r/example/comments/mirrored/a_post/"
	savedThread = "https://news.ycombinator.com/item?id=70"
)

// againUnder is the current place under a source once more, for when they are folded.
var againUnder = regexp.MustCompile(`(?s)</details>\s*<div class="places">.*?</div>`)

// withSaved has something from each source in Saved: items here, and Karakeep's bookmarks that are none.
func withSaved(t *testing.T) apptest.Podcasts {
	l := apptest.WithPodcasts(t)
	l.Again(false)
	for _, i := range []store.Item{
		{Source: "feed", ExternalID: "entry", Title: "An entry", URL: "https://example.com/entry"},
		{Source: "reddit", ExternalID: "post", Title: "A post", URL: "https://example.com/post", DiscussionURL: "https://reddit.example/r/example/comments/post/a_post/", Section: "example"},
	} {
		i.At = time.Now()
		if err := l.Store.Save(t.Context(), i); err != nil {
			t.Fatal(err)
		}
	}
	for id, link := range map[string]string{
		"story": "https://example.com/story", "entry": "https://example.com/entry", "post": "https://example.com/post",
		"thread": savedThread, "away": savedPost, "mirrored": savedRedlib, "link": "https://example.com/link",
		"episode": store.EpisodeURL + "bookmarked", // Which isn't a star.
	} {
		l.Karakeep.Bookmarks[id] = link
	}
	l.Karakeep.Lists["mine"], l.Karakeep.Lists["nested"] = []string{"link"}, []string{"thread"}
	l.SyncAll(false)
	l.Presses("/item/3/save", url.Values{"value": {"1"}})
	return l
}

func TestSavedIsApartBySource(t *testing.T) {
	l := withSaved(t)
	items := l.Count(`SELECT COUNT(*) FROM items`)
	want := map[string][]string{
		"/saved":          {"A post", "A story", "An entry", "away", "episode", "Episode 1", "link", "mirrored", "thread"},
		"/saved/feed":     {"An entry"},
		"/saved/hn":       {"A story", "thread"},
		"/saved/karakeep": {"A post", "A story", "An entry", "away", "episode", "link", "mirrored", "thread"},
		"/saved/podcast":  {"Episode 1"},
		"/saved/reddit":   {"A post", "away", "mirrored"},
		"/saved/unsorted": {"A post", "A story", "An entry", "away", "episode", "mirrored"},
	}
	places := []string{"/saved All", "/saved/feed Feeds", "/saved/hn Hacker News", "/saved/karakeep Karakeep", "/saved/unsorted Unsorted", "/lists/mine mine", "/lists/shared shared", "/lists/smart smart", "/saved/podcast Pocket Casts", "/saved/reddit Reddit"}
	for n, title := range []string{"mine", "shared", "smart"} {
		places[5+n] = l.ListOf("karakeep", title).Address() + " " + title
	}
	for path, titles := range want {
		page := l.Page(path + "?sort=title")
		checkMarkup(t, path, page)
		var got []string
		for _, found := range apptest.CardTitle.FindAllStringSubmatch(page, -1) {
			got = append(got, found[1])
		}
		if !slices.Equal(got, titles) {
			t.Errorf("%s has %q, want %q", path, got, titles)
		}
		if !strings.Contains(l.Page(path+"?sort=old"), `aria-current="true">Oldest`) {
			t.Errorf("%s isn't sorted", path)
		}
		side := apptest.Sidebar.FindString(page)
		if strings.Contains(page, "Everything") || strings.Count(side, "<details") != 1 {
			t.Errorf("%s has %s", path, side)
		}
		// Only Karakeep expands: its details come right after it.
		if _, after, _ := strings.Cut(side, ">Karakeep</span>"); !strings.Contains(strings.SplitN(after, `class="source"`, 2)[0], `data-fold="saved" open`) {
			t.Errorf("%s doesn't unfold Karakeep in %s", path, side)
		}
		var listed []string
		side = againUnder.ReplaceAllString(side, "")
		for _, link := range sideLink.FindAllStringSubmatch(side, -1) {
			at, _, _ := strings.Cut(html.UnescapeString(link[1]), "?")
			listed = append(listed, at+" "+link[3])
			if held, ok := want[at]; ok && link[4] != apptest.Itoa(int64(len(held))) {
				t.Errorf("%s counts %s in %s, want %d", path, link[4], at, len(held))
			}
			if (link[2] != "") != (at == path) {
				t.Errorf("%s marks %s wrongly", path, at)
			}
		}
		if !slices.Equal(listed, places) {
			t.Errorf("%s lists %q, want %q", path, listed, places)
		}
	}
	if n := l.Count(`SELECT COUNT(*) FROM items`); n != items {
		t.Errorf("showing them made %d items", n-items)
	}

	for path, view := range map[string]string{"/saved": "cards", "/saved/feed": "cards", "/saved/hn": "list", "/saved/karakeep": "cards", "/saved/podcast": "episodes", "/saved/reddit": "cards", "/saved/unsorted": "cards"} {
		if got := shownView(l.Page(path)); got != view {
			t.Errorf("%s opens as %q, want %q", path, got, view)
		}
	}
}

func TestSavedLeavesOutEmptySources(t *testing.T) {
	l := apptest.WithLists(t)
	l.Sync(false)
	for path, current := range map[string]string{"/saved": "", "/saved/karakeep": "", "/saved/hn": "Hacker News", "/saved/podcast": "Pocket Casts"} {
		page := l.Page(path)
		var got []string
		for _, link := range sideLink.FindAllStringSubmatch(apptest.Sidebar.FindString(page), -1) {
			if strings.HasPrefix(link[1], "/saved") {
				got = append(got, link[3])
			}
		}
		want := []string{"All", "Karakeep"}
		if current == "Hacker News" {
			want = []string{"All", current, "Karakeep"}
		} else if current != "" {
			want = append(want, current)
		}
		if !slices.Equal(got, want) || !strings.Contains(page, `class="card empty`) {
			t.Errorf("%s lists %q, want %q", path, got, want)
		}
	}
	if code := l.Code("/saved/youtube"); code != http.StatusNotFound {
		t.Errorf("got %d", code)
	}
}

func TestListsPageUnfoldsKarakeep(t *testing.T) {
	l := withSaved(t)
	for path, open := range map[string]bool{"/saved": false, "/saved/karakeep": false, "/saved/unsorted": true, l.ListOf("karakeep", "mine").Address(): true, l.ListOf("karakeep", "nested").Address(): true} {
		request := httptest.NewRequest(http.MethodGet, path, nil)
		request.AddCookie(&http.Cookie{Name: "saved", Value: "folded"})
		response := httptest.NewRecorder()
		l.Handler().ServeHTTP(response, request)
		if got := strings.Contains(response.Body.String(), `data-fold="saved" open`); got != open {
			t.Errorf("%s: open is %t", path, got)
		}
	}
}

func TestSavedThreadHasItsStorysNumbers(t *testing.T) {
	l := withSaved(t)
	if page := l.Page("/saved/hn"); !strings.Contains(page, `title="Comments" aria-label="Comments"`) || strings.Contains(page, `id="0"`) {
		t.Errorf("got %s", page)
	}
	if err := l.Store.ThreadAsked(t.Context(), "70", store.Item{ExternalID: "70", Comments: 5, Points: 6}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if page := l.Page("/saved/hn"); !strings.Contains(page, `title="5 Comments, 6 Points"`) {
		t.Errorf("got %s", page)
	}
	if err := l.Store.Save(t.Context(), store.Item{Source: "hn", ExternalID: "70", Title: "An old story", URL: "https://example.com/old", Comments: 12, Points: 34, At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if page := l.Page("/saved/hn"); !strings.Contains(page, `title="12 Comments, 34 Points"`) {
		t.Errorf("got %s", page)
	}
}

func TestAddToListOnSaved(t *testing.T) {
	l := withSaved(t)
	mine, smart := l.ListOf("karakeep", "mine"), l.ListOf("karakeep", "smart")
	page := withoutBar(l.Page("/saved/reddit"))
	if strings.Count(page, `title="Add to List">`) != 6 || strings.Count(page, `popovertarget="lists-`) != 3 || strings.Contains(page, `value="`+apptest.Itoa(mine.ID)+`"`) {
		t.Errorf("got %s", page)
	}
	// Opening the menu of a bookmark that is no item doesn't make it one.
	items := l.Count(`SELECT COUNT(*) FROM items`)
	address := "/item/0/lists?" + url.Values{"source": {"feed"}, "url": {savedPost}}.Encode()
	if !strings.Contains(page, `<a href="`+html.EscapeString(address)+`"`) {
		t.Errorf("no %s in %s", address, page)
	}
	found := l.Menu(address)
	if strings.Contains(found, "<main") || !strings.Contains(found, `name="add" value="`+apptest.Itoa(mine.ID)+`" aria-pressed="false"`) || strings.Contains(found, `value="`+apptest.Itoa(smart.ID)+`"`) {
		t.Errorf("got %s", found)
	}
	if now := l.Count(`SELECT COUNT(*) FROM items`); now != items {
		t.Errorf("there are %d items, not %d", now, items)
	}
	if page := l.Page("/reddit"); strings.Contains(page, "Add to List") {
		t.Error("it is on Reddit's own page")
	}
	// As the form of a bookmark that is no item sends it, without a script.
	form := url.Values{"source": {"feed"}, "url": {savedPost}, "add": {apptest.Itoa(mine.ID)}}
	l.Presses("/item/0/lists", form)
	l.SyncAll(false)
	if !slices.Contains(l.Karakeep.Lists["mine"], "away") || len(l.Karakeep.Bookmarks) != 8 {
		t.Errorf("Karakeep has %v and %v", l.Karakeep.Lists, l.Karakeep.Bookmarks)
	}
	if page := l.Page("/saved/reddit"); strings.Count(page, "<article") != 3 || !strings.Contains(page, `aria-pressed="true" title="Add to List"`) {
		t.Errorf("got %s", page)
	}
	if found := l.Menu(address); !strings.Contains(found, `name="remove" value="`+apptest.Itoa(mine.ID)+`" aria-pressed="true"`) {
		t.Errorf("got %s", found)
	}
	form.Del("add")
	form.Set("remove", apptest.Itoa(mine.ID))
	l.Presses("/item/0/lists", form)
	l.SyncAll(false)
	if l.Holds("away", true); slices.Contains(l.Karakeep.Lists["mine"], "away") {
		t.Errorf("Karakeep has %v", l.Karakeep.Lists)
	}
}

func TestSavedLinksTakeTheirTitlesFromKarakeep(t *testing.T) {
	l := withSaved(t)
	const link = "https://example.com/link"
	// Pressing a button on one stores it with the title it has then.
	l.Presses("/item/0/rating", url.Values{"source": {"feed"}, "url": {link}, "value": {"1"}})
	stored := l.Count(`SELECT id FROM items WHERE source = 'link'`)
	expect := func(want string) {
		t.Helper()
		if i := l.Item(int64(stored)); i.Title != want || i.URL != link || i.Rating != 1 {
			t.Errorf("got %+v, want %q", i, want)
		}
	}
	expect("link")
	l.Karakeep.Named = map[string]string{"link": "Its New Title", "away": "A Renamed Post", "story": "Not Its Title", "post": "Not Its Title", "entry": "Not Its Title"}
	l.SyncAll(false)
	expect("Its New Title")
	page := l.Page("/saved")
	for _, want := range []string{">Its New Title<", ">A Renamed Post<", ">A story<", ">A post<", ">An entry<"} {
		if !strings.Contains(page, want) {
			t.Errorf("no %s", want)
		}
	}
	if strings.Contains(page, "Not Its Title") {
		t.Error("an item lost its source's title")
	}
	l.Karakeep.Named["link"] = link // As Karakeep gives one it found no title for.
	l.SyncAll(false)
	expect("Its New Title")
}
