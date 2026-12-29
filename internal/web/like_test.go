package web_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/config"
	"github.com/maxexcloo/today/internal/store"
)

func TestTiersStayWhateverIsChosen(t *testing.T) {
	l := apptest.New(t)
	at := store.Midnight(time.Now())
	for n := range 60 {
		if err := l.Store.Save(t.Context(), store.Item{Source: "hn", ExternalID: fmt.Sprint(n + 1), Title: "Story", URL: fmt.Sprint("https://example.com/", n), Points: 100 - n, At: at}); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.Store.SetHomepage(t.Context(), []string{"3", "15", "25", "55"}); err != nil {
		t.Fatal(err)
	}
	l.Do(`UPDATE items SET read = 1 WHERE external_id IN ('1', '2')`)
	row := regexp.MustCompile(`href="/item\?id=(\d+)"[^>]*><span class="numbers ([^"]*)"`)
	for path, want := range map[string]int{"/": 60, "/?sort=top": 60, "/?top=10": 10, "/?top=half": 30, "/?top=homepage": 4, "/?unread=1": 58} {
		rows := row.FindAllStringSubmatch(l.Page(path), -1)
		if len(rows) != want {
			t.Errorf("%s has %d stories, want %d", path, len(rows), want)
		}
		for _, each := range rows {
			var n int
			fmt.Sscan(each[1], &n)
			tier := ""
			switch {
			case n <= 10:
				tier = "top-10"
			case n <= 20:
				tier = "top-20"
			case n <= 30:
				tier = "top-half"
			}
			if each[2] != tier {
				t.Errorf("%s has story %d as %q, want %q", path, n, each[2], tier)
			}
		}
	}
}

func TestLikingSaves(t *testing.T) {
	l := apptest.WithLists(t)
	l.Sync(false)
	rate := func(id, value string) {
		t.Helper()
		l.Presses("/item/"+id+"/rating", url.Values{"value": {value}})
		l.Sync(false)
	}
	rate("1", "-1")
	l.Holds("new", false)
	rate("1", "1")
	l.Rated(1, 1)
	l.Holds("new", true)

	// Neither taking the like back nor a dislike takes it off.
	for _, value := range []string{"0", "-1"} {
		rate("1", value)
		l.Holds("new", true)
		if l.Item(1).Bookmarked == 0 {
			t.Errorf("rating it %s took the bookmark off", value)
		}
	}
	l.Mark("0")
	l.Sync(false)
	l.Holds("new", false)

	// A video goes in playlists instead.
	rate("2", "1")
	l.Rated(2, 1)
	if l.Item(2).Bookmarked != 0 || len(l.Karakeep.Bookmarks) != 0 {
		t.Errorf("a video was saved: %v", l.Karakeep.Bookmarks)
	}
}

func TestLikingSavesOnlyNewsAndLinks(t *testing.T) {
	l := apptest.WithLists(t)
	for source, saves := range map[string]bool{"book": false, "feed": true, "hn": true, "link": true, "podcast": false, "reddit": true, "stremio": false, "trakt": false, "youtube": false} {
		address := "https://example.com/liked/" + source
		if err := l.Store.Save(t.Context(), store.Item{Source: source, ExternalID: "liked", Title: "Liked", URL: address, At: time.Now()}); err != nil {
			t.Fatal(err)
		}
		id := int64(l.Count(`SELECT id FROM items WHERE external_id = 'liked' AND source = '` + source + `'`))
		l.Presses("/item/"+apptest.Itoa(id)+"/rating", url.Values{"value": {"1"}})
		l.Rated(id, 1)
		if got := l.Item(id).Bookmarked != 0; got != saves {
			t.Errorf("liking from %s saves: %t, want %t", source, got, saves)
		}
	}
}

// The scripts but the player, a module, share one scope, where a later function quietly takes the place of an earlier one of its name.
func TestScriptsShareNoNames(t *testing.T) {
	from := map[string]string{}
	name := regexp.MustCompile(`(?m)^(?:async )?(?:function\*?|const|let|class) (\w+)`)
	for _, script := range []string{"navigate.js", "skim.js", "today.js"} {
		content, err := os.ReadFile("../../static/" + script)
		if err != nil {
			t.Fatal(err)
		}
		for _, each := range name.FindAllStringSubmatch(string(content), -1) {
			if other := from[each[1]]; other != "" {
				t.Errorf("%s is in both %s and %s", each[1], other, script)
			}
			from[each[1]] = script
		}
	}
}

func TestLikingWhatKarakeepHasLeavesItsBookmark(t *testing.T) {
	l, _ := apptest.WithKept(t)
	for _, value := range []string{"0", "1", "0"} {
		l.Presses("/item/1/rating", url.Values{"value": {value}})
		l.SyncAll(false)
		l.Holds("one", true)
	}
	if len(l.Karakeep.Titles) != 0 {
		t.Errorf("sent %q", l.Karakeep.Titles)
	}
}

func TestLikingAnEpisodeDoesNotStarIt(t *testing.T) {
	l := apptest.WithPodcasts(t)
	l.Again(false)
	id := int64(l.Count(`SELECT MIN(id) FROM items WHERE source = 'podcast'`))
	l.Presses("/item/"+apptest.Itoa(id)+"/rating", url.Values{"value": {"1"}})
	l.Rated(id, 1)
	if l.Item(id).Bookmarked != 0 {
		t.Error("it was starred")
	}
}

func TestLikingWithoutKarakeepOnlyLikes(t *testing.T) {
	l := apptest.WithLists(t)
	l.Config.Karakeep = config.Service{}
	l.Build()
	l.Presses("/item/1/rating", url.Values{"value": {"1"}})
	l.Rated(1, 1)
	if n := l.Count(`SELECT COUNT(*) FROM bookmarks`); n != 0 {
		t.Errorf("%d are saved", n)
	}
}

func TestLikeHoldsWhenKarakeepFails(t *testing.T) {
	l := apptest.WithLists(t)
	l.Sync(false)
	l.Config.Karakeep.Key = "hidden-key"
	l.Build()
	l.Presses("/item/1/rating", url.Values{"value": {"1"}})
	err := l.App.Karakeep.SyncBookmarks(t.Context())
	if err == nil || strings.Contains(err.Error(), "hidden-") {
		t.Errorf("got %v", err)
	}
	l.Rated(1, 1)
	l.Holds("new", false)

	// It is sent once Karakeep answers again.
	l.Config.Karakeep.Key = "key"
	l.Build()
	if err := l.App.Karakeep.SyncBookmarks(t.Context()); err != nil {
		t.Error(err)
	}
	l.Rated(1, 1)
	l.Holds("new", true)
}

func TestOpeningCommentsLikesOnlyTheUnrated(t *testing.T) {
	l := apptest.WithLists(t)
	l.Sync(false)
	thread := "https://reddit.example/r/example/comments/post/title/"
	profile := "https://reddit.example/user/one/comments/own/title/"
	if err := l.Store.Save(t.Context(), store.Item{Source: "reddit", ExternalID: "post", Title: "A post", URL: thread, DiscussionURL: thread, Section: "example", At: time.Now()},
		store.Item{Source: "reddit", ExternalID: "own", Title: "A profile's post", URL: profile, DiscussionURL: profile, Section: "u_one", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	ask := func(method, path string, headers ...string) string {
		request := httptest.NewRequest(method, path, nil)
		for n := 0; n < len(headers); n += 2 {
			request.Header.Set(headers[n], headers[n+1])
		}
		response := httptest.NewRecorder()
		l.Handler().ServeHTTP(response, request)
		if response.Code != http.StatusOK {
			t.Fatalf("%s: got %d", path, response.Code)
		}
		return response.Body.String()
	}
	const unrated = "data-unrated"
	for id, path := range map[int64]string{1: "/item?id=1", 3: "/r/example/comments/post/title/", 4: "/item/4"} {
		rate := func(value int) { l.Do(`UPDATE items SET rating = ? WHERE id = ?`, value, id) }
		// What only asks for the page, or for something else, likes nothing.
		ask(http.MethodHead, path)
		ask(http.MethodGet, path, "Sec-Purpose", "prefetch;prerender")
		ask(http.MethodGet, path, "Purpose", "prefetch")
		ask(http.MethodGet, path, "X-Moz", "prefetch")
		ask(http.MethodGet, "/api/briefing")
		ask(http.MethodGet, "/api/search?q=post")
		ask(http.MethodGet, "/")
		send(t, l, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"search","arguments":{"query":"post"}}}`, http.StatusOK)
		l.Rated(id, 0)

		if page := ask(http.MethodGet, path); !strings.Contains(page, likeOn) || strings.Contains(page, unrated) {
			t.Errorf("%s doesn't show its like", path)
		}
		l.Rated(id, 1)
		rate(-1)
		ask(http.MethodGet, path)
		l.Rated(id, -1)

		// One whose like was taken back stays without.
		l.Presses("/item/"+apptest.Itoa(id)+"/rating", url.Values{"value": {"0"}})
		if page := ask(http.MethodGet, path); strings.Contains(page, likeOn) || strings.Contains(page, unrated) {
			t.Errorf("%s was liked again", path)
		}
		l.Rated(id, 0)
	}
	if n := l.Count(`SELECT COUNT(*) FROM bookmarks`); n != 0 || len(l.Karakeep.Bookmarks) != 0 {
		t.Errorf("%d were saved", n)
	}
}

func TestCommentsMarkThePosterAndCountReplies(t *testing.T) {
	l := apptest.WithLists(t)
	nested := `{"author":"other","text":"At the end","children":[]}`
	for range 8 {
		nested = `{"author":"other","text":"A reply","children":[` + nested + `]}`
	}
	l.Web = map[string]string{"https://hn.algolia.com/api/v1/items/1": `{"author":"maker","children":[{"author":"maker","text":"First","children":[` + nested + `]},{"author":"other","text":"Last","children":[]}]}`}
	page := l.Page("/item?id=1")
	for part, want := range map[string]int{`title="Original Poster"`: 1, `<details class="comment `: 11, "9 Replies Hidden": 1, "1 Reply Hidden": 1, " Hidden": 9, ` deep" open>`: 4} {
		if got := strings.Count(page, part); got != want {
			t.Errorf("%q is there %d times, want %d", part, got, want)
		}
	}
}
