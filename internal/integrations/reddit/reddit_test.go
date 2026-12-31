package reddit_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/integrations/reddit"
	"github.com/maxexcloo/today/internal/store"
	"golang.org/x/net/html"
)

func testPage(t *testing.T, name string) *html.Node {
	t.Helper()
	file, err := os.Open(filepath.Join(apptest.Root(t), "testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	page, err := html.Parse(file)
	if err != nil {
		t.Fatal(err)
	}
	return page
}

func TestRedlibPosts(t *testing.T) {
	posts := reddit.Posts(apptest.New(t).App.Reddit, testPage(t, "listing.html"))
	if len(posts) != 6 {
		t.Fatalf("got %d posts", len(posts))
	}
	first := store.Item{
		Source: "reddit", ExternalID: "abc1", Title: "A title & more", URL: "https://example.com/story",
		DiscussionURL: "https://reddit.example/r/example/comments/abc1/a_title/", Section: "example",
		Points: 1356, Comments: 418, Picture: "https://reddit.example/thumb/b/one.jpg", At: posts[0].At, Flair: "News",
	}
	if posts[0] != first || !first.At.Equal(time.Date(2026, 12, 27, 3, 21, 22, 0, time.UTC)) {
		t.Errorf("got %+v", posts[0])
	}
	if posts[1].URL != posts[1].DiscussionURL || posts[1].Points != 0 || posts[1].Comments != 1 {
		t.Errorf("got %+v", posts[1])
	}
	if posts[4].Flair != "NSFW" || posts[5].Flair != "Spoiler" || posts[1].Flair != "" {
		t.Errorf("got %q, %q and %q", posts[4].Flair, posts[5].Flair, posts[1].Flair)
	}
	var pictures []string
	var large []store.Media
	for _, p := range posts[1:] {
		pictures = append(pictures, p.Picture)
		large = append(large, p.Media)
	}
	if !slices.Equal(large, []store.Media{{}, {Kind: "image", Width: 800, Height: 1024}, {
		Kind: "video", Width: 1280, Height: 720,
		HLS: "https://reddit.example/hls/four/HLSPlaylist.m3u8", MP4: "https://reddit.example/vid/four/720.mp4",
	}, {}, {}}) {
		t.Errorf("got %+v", large)
	}
	if !slices.Equal(pictures, []string{"", "https://reddit.example/img/three.jpg", "https://reddit.example/preview/pre/four.jpg?width=640&s=1", "", ""}) {
		t.Errorf("got %q", pictures)
	}
}

func TestRedlibThread(t *testing.T) {
	thread := reddit.ThreadOf(apptest.New(t).App.Reddit, testPage(t, "thread.html"))
	if len(thread.Replies) != 2 || len(thread.Replies[0].Replies) != 1 || thread.Replies[0].Replies[0].Author != "two" || thread.Replies[0].Points != 180 || thread.Replies[0].Poster || !thread.Replies[0].Replies[0].Poster {
		t.Fatalf("got %+v", thread.Replies)
	}
	body := string(thread.Body)
	if !strings.Contains(body, `href="https://reddit.example/r/other"`) || strings.Contains(body, "script") {
		t.Errorf("got %s", body)
	}
	if reply := string(thread.Replies[0].Replies[0].Body); !strings.Contains(reply, `src="/media/preview/pre/two.png?s=1"`) {
		t.Errorf("got %s", reply)
	}
}

func TestMediaServesOnlyRedditsMedia(t *testing.T) {
	var asked []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.RequestURI())
		if r.Header.Get("Cookie") != "" {
			t.Error("passed on a cookie")
		}
		switch r.URL.Path {
		case "/img/away.jpg":
			http.Redirect(w, r, "/settings", http.StatusFound)
		case "/img/page.jpg":
			w.Header().Set("Content-Type", "text/html")
		default:
			w.Header().Set("Content-Type", "video/mp4")
			http.ServeContent(w, r, "", time.Unix(1000, 0), strings.NewReader("0123456789"))
		}
	}))
	defer server.Close()
	l := apptest.New(t)
	l.SetRedlib(server.URL)
	handler := l.Handler()
	get := func(method, path string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, path, nil)
		request.Header.Set("Cookie", "secret=1")
		request.Header.Set("Range", "bytes=2-4")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response
	}

	got := get(http.MethodGet, "/media/vid/one/720.mp4?s=1")
	if got.Code != http.StatusPartialContent || got.Body.String() != "234" || got.Header().Get("Content-Range") != "bytes 2-4/10" || !slices.Equal(asked, []string{"/vid/one/720.mp4?s=1"}) {
		t.Errorf("got %d %q %v, asked for %q", got.Code, got.Body, got.Header(), asked)
	}
	asked = nil
	for _, path := range []string{
		"/media/settings", "/media/r/example", "/media//example.com/img/a.jpg", "/media/img/", "/media/img/../settings", "/media/img/%2e%2e/settings",
		"/media/img/..%2fsettings", "/media/img/a%2f..%2f..%2fsettings", "/media/img/%252e%252e/settings", "/media/https://example.com/a.jpg", "/media/img/a.jpg%00",
	} {
		if got := get(http.MethodGet, path); got.Code < 300 || len(asked) != 0 {
			t.Errorf("%s: got %d, asked for %q", path, got.Code, asked)
		}
	}
	if got := get(http.MethodPost, "/media/img/a.jpg"); got.Code != http.StatusMethodNotAllowed || len(asked) != 0 {
		t.Errorf("POST: got %d, asked for %q", got.Code, asked)
	}
	for _, path := range []string{"/media/img/away.jpg", "/media/img/page.jpg"} {
		if got := get(http.MethodGet, path); got.Code != http.StatusBadGateway {
			t.Errorf("%s: got %d", path, got.Code)
		}
	}
}

func TestFailedFetchKeepsAPeriodsPosts(t *testing.T) {
	l := apptest.New(t)
	round := "old"
	down := map[string]bool{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		names := strings.Split(strings.Split(r.URL.Path, "/")[2], "+")
		if down[names[0]] {
			http.Error(w, "Down", http.StatusBadGateway)
			return
		}
		for _, name := range names {
			if name == "quiet" && len(names) > 1 {
				continue // Crowded out of its group.
			}
			fmt.Fprintf(w, `<div class="post" id="%[1]s-%[2]s"><a class="post_subreddit">r/%[1]s</a><span class="created" title="Jan 02 2020, 03:04:05 UTC"></span>
				<h2 class="post_title"><a>A post</a></h2><a class="post_comments" href="/%[1]s" title="1 comment"></a></div>`, name, round)
		}
	}))
	defer server.Close()
	l.SetRedlib(server.URL)
	subreddits := []string{"a", "b", "c", "d", "e", "quiet", "g"}
	update := func() ([]string, error) {
		failed := reddit.UpdatePeriod(l.App.Reddit, t.Context(), subreddits, "week")
		items, err := l.Items(t.Context(), "id IN (SELECT item_id FROM listed WHERE period = 'week')")
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, i := range items {
			ids = append(ids, i.ExternalID)
		}
		slices.Sort(ids)
		return ids, failed
	}
	old := []string{"a-old", "b-old", "c-old", "d-old", "e-old", "g-old", "quiet-old"}
	if got, err := update(); err != nil || !slices.Equal(got, old) {
		t.Fatalf("got %v, %v", got, err)
	}
	round, down["a"] = "new", true
	if got, err := update(); err == nil || !slices.Equal(got, old) {
		t.Errorf("got %v, %v when most failed", got, err)
	}
	down = map[string]bool{"g": true}
	if got, err := update(); err == nil || !slices.Equal(got, []string{"a-new", "b-new", "c-new", "d-new", "e-new", "g-old", "quiet-new"}) {
		t.Errorf("got %v, %v when one failed", got, err)
	}
}

// A period that keeps failing by itself takes turns with the others, and is caught up on once it works.
func TestFailingPeriodDoesNotHoldUpTheRest(t *testing.T) {
	var asked []string
	down := true
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			fmt.Fprint(w, `<div id="feed_list"><a href="/r/a">a</a></div>`)
			return
		}
		period := r.FormValue("t")
		if period != "day" {
			asked = append(asked, period)
		}
		if period == "week" && down {
			http.Error(w, "Down", http.StatusBadGateway)
			return
		}
		fmt.Fprint(w, `<div class="post" id="one"><a class="post_subreddit">r/a</a><span class="created" title="Jan 02 2020, 03:04:05 UTC"></span>
			<h2 class="post_title"><a>A post</a></h2><a class="post_comments" href="/a" title="1 comment"></a></div>`)
	}))
	defer server.Close()
	l := apptest.New(t)
	l.SetRedlib(server.URL)
	for _, want := range []string{"week", "month", "year", "all", "week"} {
		asked = nil
		err := reddit.UpdateNow(l.App.Reddit, t.Context())
		if !slices.Equal(asked, []string{want}) || (err != nil) != (want == "week") {
			t.Errorf("asked for %v with %v, want %s", asked, err, want)
		}
	}
	down = false
	for _, want := range [][]string{{"week"}, nil} {
		asked = nil
		if err := reddit.UpdateNow(l.App.Reddit, t.Context()); err != nil || !slices.Equal(asked, want) {
			t.Errorf("asked for %v with %v, want %v once it works", asked, err, want)
		}
	}
}

// The list is kept even when there are no posts, without Redlib's own feeds of everything.
func TestFollowedSubredditsAreKept(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `<div id="feed_list"><a href="/">Home</a><a href="/r/popular">Popular</a><a href="/r/all">All</a>
			<a href="/r/quiet">quiet</a><a href="/r/beta">beta</a><a href="/r/Alpha">Alpha</a></div>`)
	}))
	defer server.Close()
	l := apptest.New(t)
	l.SetRedlib(server.URL)
	reddit.UpdateNow(l.App.Reddit, t.Context())
	if got, err := l.Store.Setting(t.Context(), "subreddits"); err != nil || got != "quiet beta Alpha" {
		t.Errorf("got %q, %v", got, err)
	}
}
