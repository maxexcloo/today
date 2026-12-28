package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/html"
)

var testRedlib = redlib{public: "https://reddit.example"}

func testPage(t *testing.T, name string) *html.Node {
	t.Helper()
	file, err := os.Open(filepath.Join("testdata", name))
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
	posts := testRedlib.posts(testPage(t, "listing.html"))
	if len(posts) != 6 {
		t.Fatalf("got %d posts", len(posts))
	}
	first := item{
		Source: "reddit", ExternalID: "abc1", Title: "A title & more", URL: "https://example.com/story",
		DiscussionURL: "https://reddit.example/r/example/comments/abc1/a_title/", Section: "example",
		Points: 1356, Comments: 418, Picture: "https://reddit.example/thumb/b/one.jpg", At: posts[0].At,
	}
	if posts[0] != first || !first.At.Equal(time.Date(2026, 12, 27, 3, 21, 22, 0, time.UTC)) {
		t.Errorf("got %+v", posts[0])
	}
	if posts[1].URL != posts[1].DiscussionURL || posts[1].Points != 0 || posts[1].Comments != 1 {
		t.Errorf("got %+v", posts[1])
	}
	var pictures []string
	var large []media
	for _, p := range posts[1:] {
		pictures = append(pictures, p.Picture)
		large = append(large, p.Media)
	}
	if !slices.Equal(large, []media{{}, {Kind: "image", Width: 800, Height: 1024}, {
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
	thread := testRedlib.thread(testPage(t, "thread.html"))
	if len(thread.Replies) != 2 || len(thread.Replies[0].Replies) != 1 || thread.Replies[0].Replies[0].Author != "two" || thread.Replies[0].Points != 180 {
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
	handler := (&app{redlib: redlib{url: server.URL}}).handler()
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

// Fetching an item again must not lose what the reader did with it.
func TestSaveKeepsReaderState(t *testing.T) {
	store, err := openStore(filepath.Join(t.TempDir(), "today.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.db.Close()
	seen := time.Unix(1000, 0)
	video := media{Kind: "video", Width: 1280, Height: 720, MP4: "https://reddit.example/vid/one.mp4"}
	if err := store.save(t.Context(), item{Source: "hn", ExternalID: "1", Title: "Old", Points: 1, At: seen, Media: media{Kind: "image"}}); err != nil {
		t.Fatal(err)
	}
	if err := store.exec(t.Context(), `UPDATE items SET rating = 1, read = 1, watch = 'later'`); err != nil {
		t.Fatal(err)
	}
	if err := store.save(t.Context(), item{Source: "hn", ExternalID: "1", Title: "New", Points: 9, At: time.Now(), Media: video}); err != nil {
		t.Fatal(err)
	}
	i, err := store.item(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if i.Title != "New" || i.Points != 9 || !i.At.Equal(seen) || i.Rating != 1 || !i.Read || i.Watch != "later" || i.Media != video {
		t.Errorf("got %+v", i)
	}
}

func TestChooseTakesTheTopOfASource(t *testing.T) {
	var items []item
	for n := range 30 {
		items = append(items, item{ID: int64(30 - n), Points: 1 + (n*7)%30, Read: n == 0, At: time.Unix(int64(30-n), 0)})
	}
	items = append(items, item{ID: 31}) // Its points are hidden.
	got, _ := view{Source: "hn", Top: "10"}.choose(items)
	if len(got) != 10 || !slices.IsSortedFunc(got, func(x, y item) int { return y.At.Compare(x.At) }) ||
		slices.ContainsFunc(got, func(i item) bool { return i.Points < 21 }) {
		t.Errorf("got %+v", got)
	}
	if got, _ := (view{Source: "hn", Sort: "top"}).choose(items); len(got) != 31 || got[0].Points != 30 {
		t.Errorf("got %d items, first %+v", len(got), got[0])
	}
	if got, _ := (view{Source: "hn", Unread: true}).choose(items); len(got) != 30 {
		t.Errorf("got %d unread items", len(got))
	}
	if got, _ := (view{Source: "youtube", Top: "10"}).choose(items); len(got) != 31 {
		t.Errorf("got %d videos", len(got))
	}
}

func TestBalancedTakesEverySubredditInTurn(t *testing.T) {
	items := []item{
		{ID: 1, Section: "big", Points: 900}, {ID: 2, Section: "big", Points: 800}, {ID: 3, Section: "big", Points: 700},
		{ID: 4, Section: "small", Points: 5}, {ID: 5, Section: "small", Points: 9}, {ID: 6, Section: "middle", Points: 60},
	}
	order := func(v view) []int64 {
		v.Source = "reddit"
		likely, _ := v.choose(items)
		return ids(likely)
	}
	if got := order(view{}); !slices.Equal(got, []int64{1, 6, 5, 2, 4, 3}) {
		t.Errorf("got %v", got)
	}
	if got := order(view{Top: "half"}); !slices.Equal(got, []int64{1, 6, 5}) {
		t.Errorf("got %v as the top half", got)
	}
	if got := order(view{Sort: "top"}); !slices.Equal(got, []int64{1, 2, 3, 6, 5, 4}) {
		t.Errorf("got %v by points", got)
	}
}

func TestFailedFetchKeepsAPeriodsPosts(t *testing.T) {
	store, err := openStore(filepath.Join(t.TempDir(), "today.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.db.Close()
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
	a := &app{redlib: redlib{client: server.Client(), url: server.URL}, store: store}
	subreddits := []string{"a", "b", "c", "d", "e", "quiet", "g"}
	update := func() ([]string, error) {
		failed := a.updatePeriod(t.Context(), subreddits, "week")
		items, err := store.items(t.Context(), "id IN (SELECT item_id FROM listed WHERE period = 'week')")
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

func TestPageKeepsHeadingsAcrossPages(t *testing.T) {
	groups := []group{
		{day: "Monday", Cards: cards(make([]item, 90), 1)}, {day: "Monday", Unlikely: true, Cards: cards(make([]item, 20), 91)},
		{day: "Sunday", Cards: cards(make([]item, 5), 1)},
	}
	first, further := page(groups, 0)
	if !further || len(first) != 2 || first[0].Heading != "Monday" || first[1].Heading != "" || len(first[1].Cards) != 10 {
		t.Errorf("got %d groups, further %v", len(first), further)
	}
	second, further := page(groups, pageSize)
	if further || len(second) != 2 || second[0].Heading != "Monday" || second[0].Cards[0].Number != 101 || second[1].Heading != "Sunday" {
		t.Errorf("got %d groups, further %v", len(second), further)
	}
}

func TestSidebarListsEveryFollowedSubreddit(t *testing.T) {
	store, err := openStore(filepath.Join(t.TempDir(), "today.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.db.Close()
	today := midnight(time.Now())
	for n, section := range []string{"Beta", "Beta", "Beta", "alpha", "stray"} {
		if err := store.save(t.Context(), item{Source: "reddit", ExternalID: fmt.Sprint(n), Title: "A post", Section: section, At: today}); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.exec(t.Context(), `UPDATE items SET read = 1 WHERE external_id = '0'`); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `<div id="feed_list"><a href="/">Home</a><a href="/r/popular">Popular</a><a href="/r/all">All</a>
			<a href="/r/quiet">quiet</a><a href="/r/beta">beta</a><a href="/r/Alpha">Alpha</a></div>`)
	}))
	defer server.Close()
	a := &app{redlib: redlib{client: server.Client(), url: server.URL}, store: store}
	reddit := func(sub, cookie string) (place, []string) {
		request := httptest.NewRequest(http.MethodGet, "/", nil)
		request.Header.Set("Cookie", cookie)
		sections, err := a.places(request, view{Source: "reddit", Sub: sub}, "News", today)
		if err != nil {
			t.Fatal(err)
		}
		news := sections[0].Places
		last := news[len(news)-1]
		var labels []string
		for _, p := range last.Places {
			label := fmt.Sprint(p.Label, " ", p.Count)
			if p.Current {
				label += " current"
			}
			labels = append(labels, label)
		}
		return last, labels
	}

	if _, got := reddit("", ""); !slices.Equal(got, []string{"r/Beta 2", "r/alpha 1", "r/stray 1"}) {
		t.Errorf("got %q before Redlib is read", got)
	}
	a.updateReddit(t.Context()) // Fails as there are no posts, after keeping the list.
	if got, labels := reddit("BETA", ""); got.Count != 4 || got.Current || got.Folded || !slices.Equal(labels, []string{"r/beta 2 current", "r/Alpha 1", "r/quiet 0"}) {
		t.Errorf("got %+v", got)
	}
	if got, labels := reddit("other", "reddit=folded"); !got.Folded || !slices.Equal(labels, []string{"r/beta 2", "r/Alpha 1", "r/other 0 current", "r/quiet 0"}) {
		t.Errorf("got %+v", got)
	}
}

func TestLayoutIsRemembered(t *testing.T) {
	store, err := openStore(filepath.Join(t.TempDir(), "today.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.db.Close()
	posts := []item{
		{Source: "reddit", ExternalID: "1", Title: "One", Section: "one", Picture: "https://reddit.example/img/one.jpg", At: time.Now(),
			Media: media{Kind: "video", Width: 720, Height: 1280, MP4: "https://reddit.example/vid/one.mp4"}},
		{Source: "reddit", ExternalID: "2", Title: "Two", Section: "two", At: time.Now()},
	}
	if err := store.save(t.Context(), posts...); err != nil {
		t.Fatal(err)
	}
	handler := (&app{store: store}).handler()
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/reddit?day=2026-01-31&view=list", nil))
	if location := response.Header().Get("Location"); location != "/reddit?day=2026-01-31" {
		t.Errorf("went to %q", location)
	}
	request := httptest.NewRequest(http.MethodGet, "/r/one", nil)
	request.AddCookie(response.Result().Cookies()[0])
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if !strings.Contains(response.Body.String(), `<body class="list `) {
		t.Error("the list wasn't kept")
	}
	if page := response.Body.String(); strings.Count(page, "<article") != 1 || strings.Contains(page, "<img") || strings.Contains(page, "<video") {
		t.Error("the list has another subreddit's post or its media")
	}
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/reddit", nil))
	if !strings.Contains(response.Body.String(), `<video width="288" height="512"`) {
		t.Error("the cards have no video in its shape")
	}
}

func TestExamplesUseTheStrongestSignal(t *testing.T) {
	store, err := openStore(filepath.Join(t.TempDir(), "today.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.db.Close()
	for n := range 50 {
		if err := store.save(t.Context(), item{Source: "hn", ExternalID: fmt.Sprint(n), Title: "A story", At: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.exec(t.Context(), `UPDATE items SET read = id != 50, rating = CASE id WHEN 1 THEN -1 WHEN 2 THEN 1 ELSE 0 END,
		watch = CASE WHEN id IN (1, 3) THEN 'later' ELSE '' END`); err != nil {
		t.Fatal(err)
	}
	if err := store.exec(t.Context(), `INSERT INTO bookmarks (item_id, wanted, at) VALUES (2, 1, 1), (4, 1, 1), (5, 0, 1)`); err != nil {
		t.Fatal(err)
	}
	// Item 6 is in a list the reader fills, and item 7 in a smart one.
	if err := store.exec(t.Context(), `INSERT INTO lists (id, service, title, editable) VALUES (1, 'karakeep', 'Mine', 1), (2, 'karakeep', 'Smart', 0);
		UPDATE items SET url = id;
		INSERT INTO entries VALUES (1, 'a', '6', '', '', 0, 0), (2, 'b', '7', '', '', 0, 0)`); err != nil {
		t.Fatal(err)
	}
	acted, total, err := (&app{store: store}).acted(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var counts []int
	for _, e := range rank(acted, nil).Examples {
		counts = append(counts, len(e.Stories))
	}
	if !slices.Equal(counts, []int{1, 1, 1, 1, 1, maxExamples}) || total != 49 {
		t.Errorf("got %v, %d in total", counts, total)
	}
}

func TestScoresIgnoreBadReplies(t *testing.T) {
	store, err := openStore(filepath.Join(t.TempDir(), "today.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.db.Close()
	for n := range 8 {
		if err := store.save(t.Context(), item{Source: "hn", ExternalID: fmt.Sprint(n), Title: "A story", At: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.exec(t.Context(), `UPDATE items SET rating = 1 WHERE id <= 5`); err != nil {
		t.Fatal(err)
	}
	reply := "Sorry, I can't {do that}"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": reply}}}})
	}))
	defer server.Close()
	a := &app{ai: &ai{client: server.Client(), url: server.URL}, store: store}

	if err := a.updateScores(t.Context()); err == nil {
		t.Error("a malformed reply succeeded")
	}
	if unlikely, err := store.items(t.Context(), "id IN (SELECT item_id FROM scores)"); err != nil || len(unlikely) != 0 {
		t.Errorf("got %v, %v", unlikely, err)
	}

	reply = "```json\n" + `{"scores":[{"id":6,"score":10},{"id":7,"score":900},{"id":8},{"id":99,"score":10}]}` + "\n```"
	if err := a.updateScores(t.Context()); err != nil {
		t.Fatal(err)
	}
	scored, err := store.items(t.Context(), "id IN (SELECT item_id FROM scores)")
	if err != nil || len(scored) != 1 || scored[0].ID != 6 || scored[0].Score != 10 {
		t.Errorf("got %+v, %v", scored, err)
	}
}

func TestFeedsLeaveOutShorts(t *testing.T) {
	store, err := openStore(filepath.Join(t.TempDir(), "today.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.db.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/feeds" {
			fmt.Fprint(w, `[]`)
			return
		}
		if r.FormValue("after_entry_id") != "0" {
			fmt.Fprint(w, `{"entries":[]}`)
			return
		}
		fmt.Fprint(w, `{"entries":[
			{"id":1,"title":"A video","url":"https://www.youtube.com/watch?v=one","feed":{"title":"A channel"}},
			{"id":2,"title":"A Short","url":"https://www.youtube.com/shorts/two","feed":{"title":"A channel"}}]}`)
	}))
	defer server.Close()
	a := &app{miniflux: &miniflux{client: server.Client(), url: server.URL}, store: store}
	if err := a.updateFeeds(t.Context()); err != nil {
		t.Fatal(err)
	}
	items, err := store.items(t.Context(), "TRUE")
	if err != nil || len(items) != 1 || items[0].Title != "A video" {
		t.Errorf("got %+v, %v", items, err)
	}
	if last, _ := store.setting(t.Context(), "miniflux-entry"); last != "2" {
		t.Errorf("got %q as the last entry", last)
	}
}

// Balanced goes by every post, so reading some moves none past the start of the next page.
func TestReadingLeavesBalancedOrder(t *testing.T) {
	var items []item
	for n := range 12 {
		items = append(items, item{ID: int64(n + 1), Section: []string{"one", "two", "two"}[n%3], Points: 100 - n})
	}
	v := view{Source: "reddit", Unread: true}
	before, _ := v.choose(items)
	items[0].Read, items[3].Read = true, true
	after, _ := v.choose(items)
	want := slices.DeleteFunc(before, func(i item) bool { return i.ID == 1 || i.ID == 4 })
	if !slices.EqualFunc(after, want, func(x, y item) bool { return x.ID == y.ID }) {
		t.Errorf("got %v, want %v", after, want)
	}
}
