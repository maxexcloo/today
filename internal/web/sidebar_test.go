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

var sideLink = regexp.MustCompile(`<a href="([^"]*)" (?:title="[^"]*" )? ?(aria-current="page")?>(?:<span><svg aria-hidden="true"><use href="#icon-\w+" /></svg>)?([^<]*)(?:</span>)? <small(?: class="zero")?>(\d+)</small></a>`)

var sidebarSub = regexp.MustCompile(`<a [^>]*href="/r/(\w+)"`)

func testVisits(t *testing.T) (l *apptest.Test, open func(path, from string) string) {
	l, _ = testAddresses(t)
	if err := l.Store.SetSetting(t.Context(), "subreddits", "delta Beta alpha Example"); err != nil {
		t.Fatal(err)
	}
	handler := l.Handler()
	return l, func(path, from string) string {
		request := httptest.NewRequest(http.MethodGet, path, nil)
		request.Header.Set("Referer", from)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusOK {
			t.Errorf("%s: got %d", path, response.Code)
		}
		return response.Body.String()
	}
}

func TestVisitsAreCountedOnce(t *testing.T) {
	l, open := testVisits(t)
	const here = "http://example.com"
	for _, test := range []struct {
		path, from string
		want       int
	}{
		{"/r/beta", "", 1},
		{"/r/beta/", here + "/", 1},
		{"/r/BETA/top?t=week&unread=1", here + "/reddit?t=week&unread=1", 1},
		{"/r/beta", here + "/r/alpha", 1},
		{"/r/beta", here + "/r/beta/comments/abc1/a_post/", 1},
		{"/r/beta", "https://reddit.example/r/beta", 1},
		{"/r/beta/new", here + "/r/beta", 0},
		{"/r/beta", here + "/r/Beta/new/", 0},
		{"/r/beta?unread=1", here + "/r/beta/top?t=week", 0},
		{"/r/beta?day=2026-01-31", here + "/r/beta", 0},
		{"/r/beta?from=100", "", 0},
		{"/r/other", "", 0},
		{"/reddit", "", 0},
	} {
		l.Do(`DELETE FROM visits`)
		open(test.path, test.from)
		if got := l.Count(`SELECT IFNULL(SUM(count), 0) FROM visits`); got != test.want {
			t.Errorf("%s from %q: got %d, want %d", test.path, test.from, got, test.want)
		}
	}
}

func TestSidebarIsSortedByWhatIsLiked(t *testing.T) {
	l, open := testVisits(t)
	expect := func(page string, want ...string) {
		t.Helper()
		var got []string
		for _, link := range sidebarSub.FindAllStringSubmatch(page, -1) {
			if !slices.Contains(got, link[1]) {
				got = append(got, link[1])
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	day := func(ago int) string { return time.Now().AddDate(0, 0, -ago).Format(time.DateOnly) }

	expect(open("/", ""), "alpha", "Beta", "delta", "Example")
	open("/r/DELTA", "")
	expect(open("/r/delta", ""), "delta", "alpha", "Beta", "Example")

	// Opened posts count, but not ones skipped over or older than 90 days.
	for n, p := range []struct {
		sub     string
		ago     int
		skipped bool
	}{{"beta", 1, false}, {"BETA", 2, false}, {"Beta", 90, false}, {"alpha", 91, false}, {"alpha", 92, false}, {"alpha", 1, true}, {"alpha", 2, true}, {"alpha", 3, true}, {"alpha", 4, true}} {
		id := int64(100 + n)
		l.Do(`INSERT INTO items (id, source, external_id, title, url, discussion_url, section, points, comments, picture, at, read)
			VALUES (?1, 'reddit', ?1, 'A post', '', '', ?2, 0, 0, '', ?3, 1)`, id, p.sub, time.Now().AddDate(0, 0, -p.ago).Unix())
		if p.skipped {
			l.Do(`INSERT INTO skipped VALUES (?, 0)`, id)
		}
	}
	expect(open("/", ""), "Beta", "delta", "alpha", "Example")

	// Old visits don't count, and go with the next one.
	l.Do(`INSERT INTO visits VALUES ('example', ?, 50), ('alpha', ?, 7)`, day(91), day(90))
	expect(open("/", ""), "alpha", "Beta", "delta", "Example")
	open("/r/example", "")
	expect(open("/", ""), "alpha", "Beta", "delta", "Example")
	if got := l.Count(`SELECT COUNT(*) FROM visits WHERE count >= 7`); got != 1 {
		t.Errorf("kept %d old days, want 1", got)
	}

	// A like outweighs opening posts, and a dislike puts one below those left alone.
	l.Do(`UPDATE items SET rating = 1 WHERE id = 100`)
	expect(open("/", ""), "Beta", "alpha", "delta", "Example")
	l.Do(`UPDATE items SET rating = -1, watch = 'later' WHERE id IN (100, 101)`)
	expect(open("/hn", ""), "alpha", "delta", "Example", "Beta")
}

func TestVisitThatIsNotRecordedStillShowsThePage(t *testing.T) {
	l, open := testVisits(t)
	l.Do(`CREATE TRIGGER refuse BEFORE INSERT ON visits BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	open("/r/beta", "")
	if got := l.Count(`SELECT COUNT(*) FROM visits`); got != 0 {
		t.Errorf("recorded %d visits", got)
	}
}

func TestQueueListsPlaylistsInItsSidebar(t *testing.T) {
	l, _ := testAddresses(t)
	l.Watch("2", "later")
	if err := l.Store.Save(t.Context(), store.Item{Source: "youtube", ExternalID: "5", Title: "Another video", URL: store.VideoURL("another"), At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	l.Watch("5", "later")
	unsent := apptest.Itoa(l.List("Unsent").ID)
	want := []string{"/queue All 2", "/queue/podcast Pocket Casts 0", "/queue/in-progress In Progress 0", "/queue/unplayed Unplayed 0", "/queue/stremio Stremio 0", "/queue/youtube YouTube 2", "/playlist?list=mine mine 1", "/lists/" + unsent + " Unsent 0"}
	handler := l.Handler()
	for path, current := range map[string]string{
		"/queue":                        "All",
		"/queue/youtube":                "YouTube",
		"/queue/playlist":               "", // Its page is still there, without a place.
		"/playlist?list=mine":           "mine",
		"/lists/" + unsent:              "Unsent",
		"/lists/" + unsent + "/delete":  "Unsent",
		"/lists/" + unsent + "/rename":  "Unsent",
		"/queue/youtube?sort=new":       "YouTube",
		"/playlist?list=mine&sort=none": "mine",
	} {
		for _, state := range []string{"open", "folded"} {
			request := httptest.NewRequest(http.MethodGet, path, nil)
			request.AddCookie(&http.Cookie{Name: "queue-youtube", Value: state})
			request.AddCookie(&http.Cookie{Name: "reddit", Value: "folded"})
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			page := response.Body.String()
			side := apptest.Sidebar.FindString(page)
			end := strings.LastIndex(side, "</details>")
			list, after := side[:end], side[end:]
			var got []string
			for _, link := range sideLink.FindAllStringSubmatch(list, -1) {
				got = append(got, html.UnescapeString(link[1])+" "+link[3]+" "+link[4])
				if (link[2] != "") != (link[3] == current) {
					t.Errorf("%s: %s is marked wrongly", path, link[3])
				}
			}
			if !slices.Equal(got, want) {
				t.Errorf("%s: got %q", path, got)
			}
			if strings.Contains(side, `data-fold="queue-youtube" open`) != (state == "open") {
				t.Errorf("%s: isn't %s", path, state)
			}
			// A folded playlist still shows when it is the current one.
			if under := current != "" && current != "All" && current != "YouTube"; strings.Contains(after, ">"+current+" <small") != under {
				t.Errorf("%s: got %s after the list", path, after)
			}
			if strings.Contains(page, `aria-label="Playlists"><a`) {
				t.Errorf("%s still has a row of playlists", path)
			}
		}
	}
}

func TestQueueWithoutYouTubeListsWhatIsQueuedHere(t *testing.T) {
	l := apptest.WithLists(t)
	l.Sync(false)
	l.Watch("2", "later")
	l.Do(`DELETE FROM settings WHERE name = 'youtube-token'`)
	for _, path := range []string{"/queue", "/queue/youtube", "/queue/playlist"} {
		page := l.Page(path)
		side := apptest.Sidebar.FindString(page)
		if strings.Count(page, "<article") != 1 || !strings.Contains(side, ">Today <small>1<") || strings.Contains(side, ">mine <") {
			t.Errorf("%s: got %s", path, side)
		}
	}
}

func TestSavedListsItsListsInItsSidebar(t *testing.T) {
	l := apptest.WithLists(t)
	l.Karakeep.Bookmarks = map[string]string{"one": "https://example.com/one", "two": "https://example.com/two", "three": "https://example.com/three"}
	l.Karakeep.Lists["mine"], l.Karakeep.Lists["nested"] = []string{"one"}, []string{"two"}
	l.Sync(false)
	if err := l.App.Karakeep.ReadBookmarks(t.Context()); err != nil {
		t.Fatal(err)
	}
	address := func(title string) string { return "/lists/" + apptest.Itoa(l.ListOf("karakeep", title).ID) }
	mine, nested := address("mine"), address("nested")
	order := regexp.MustCompile(`(?s)<div class="order"`)
	summary := regexp.MustCompile(`<summary><span><svg aria-hidden="true"><use href="#icon-(?:save|karakeep)" /></svg><b>([^<]*)</b></span>`)
	heading := regexp.MustCompile(`<h1 title="[^"]*">([^<]*)</h1>`)
	for _, test := range []struct{ path, sort, current, summary, heading string }{
		{"/saved", "", "All", "All", ""},
		{"/saved", "?sort=old", "All", "All", ""},
		{"/saved/karakeep", "", "Karakeep", "Karakeep", ""},
		{mine, "", "mine", "mine", "mine"},
		{mine, "?sort=title", "mine", "mine", "mine"},
		{mine + "/rename", "", "mine", "mine", ""},
		{mine + "/delete", "", "mine", "mine", ""},
		{nested, "", "", "Saved", "mine / nested"},
		{nested + "/rename", "", "", "Saved", ""},
	} {
		want := []string{"/saved" + test.sort + " All 3", "/saved/karakeep" + test.sort + " Karakeep 3", "/saved/unsorted" + test.sort + " Unsorted 1", mine + test.sort + " mine 2", address("shared") + test.sort + " shared 0", address("smart") + test.sort + " smart 0"}
		page := l.Page(test.path + test.sort)
		side := apptest.Sidebar.FindString(page)
		var got []string
		list := side[:max(0, strings.LastIndex(side, "</details>"))] // What follows is the current list, for when they are folded.
		for _, link := range sideLink.FindAllStringSubmatch(list, -1) {
			got = append(got, html.UnescapeString(link[1])+" "+link[3]+" "+link[4])
			if (link[2] != "") != (link[3] == test.current) {
				t.Errorf("%s: %s is marked wrongly", test.path, link[3])
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: got %q, want %q", test.path, got, want)
		}
		if !strings.HasPrefix(side, `<nav aria-label="Saved">`) || !strings.Contains(side, `title="mine"`) || order.MatchString(page) || strings.Contains(page, `aria-label="Lists"><a`) {
			t.Errorf("%s: got %s", test.path, page)
		}
		if match := summary.FindStringSubmatch(page); match == nil || match[1] != test.summary {
			t.Errorf("%s: its menu is called %q", test.path, match)
		}
		if match := heading.FindStringSubmatch(page); (match == nil) != (test.heading == "") || match != nil && match[1] != test.heading {
			t.Errorf("%s: its heading is %q", test.path, match)
		}
	}
}

func TestChannelsAndShowsAreSortedByWhatIsLiked(t *testing.T) {
	l, _ := apptest.WithChannels(t)
	l.Feeds(false)
	l.Store.SetSetting(t.Context(), "subreddits", "alpha beta")
	first := func(want string) {
		t.Helper()
		if got := apptest.Under(l.Page("/youtube")); !strings.HasPrefix(got[0], want) {
			t.Errorf("got %q, want %s first", got, want)
		}
	}
	first("/channel/UCnew")
	l.Page("/channel/UCtwo?sort=new")
	l.Page("/channel/UCtwo?from=100")
	first("/channel/UCtwo")
	if got := l.Count(`SELECT SUM(count) FROM visits WHERE sub = 'youtube:UCtwo'`); got != 1 {
		t.Errorf("counted %d visits", got)
	}
	// Opened videos count too, on the channel with that ID alone.
	l.Do(`INSERT INTO visits VALUES ('beta', ?, 5)`, time.Now().Format(time.DateOnly))
	l.Do(`UPDATE items SET read = 1 WHERE external_id = '13'`)
	l.Page("/channel/UCown")
	first("/channel/UCown")
	if page := l.Page("/reddit"); strings.Index(page, "r/beta") > strings.Index(page, "r/alpha") {
		t.Error("a subreddit's visits were lost")
	}
}

func TestChannelPageOffersItsChoices(t *testing.T) {
	l, _ := apptest.WithChannels(t)
	l.Feeds(false)
	l.SetModel("http://127.0.0.1:1")
	old := store.Midnight(time.Now()).AddDate(0, 0, -30).Add(time.Hour)
	l.Do(`UPDATE items SET at = ? WHERE external_id = '13'`, old.Unix())
	page := html.UnescapeString(l.Page("/channel/UCown?unread=1"))
	for _, want := range []string{`href="/channel/UCown?sort=new&unread=1"`, `href="/channel/UCown" aria-label="Show Read"`, `class="more" href="/channel/UCown?day=` + old.Format(time.DateOnly) + `&unread=1"`, `<body class="thumbnails `} {
		if !strings.Contains(page, want) {
			t.Errorf("no %s in %s", want, page)
		}
	}
	page = l.Page("/channel/UCown?day=" + old.Format(time.DateOnly))
	if !strings.Contains(page, "Video 13") || strings.Contains(page, `class="more"`) {
		t.Errorf("got %s", page)
	}
}

func TestListsFoldApart(t *testing.T) {
	l, _ := apptest.WithChannels(t)
	l.Feeds(false)
	if err := l.Store.SetFollows(t.Context(), "podcast", []store.Follow{{ID: apptest.UUID(100), Title: "A show"}}, true); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		path, cookie, fold string
		open               bool
	}{
		{"/youtube", "", "youtube", true},
		{"/youtube", "youtube=folded; podcast=open", "youtube", false},
		{"/youtube", "podcast=folded; queue-youtube=folded; all-youtube=folded", "youtube", true},
		{"/settings", "", "youtube", true},
		{"/settings", "", "podcast", true},
		{"/settings", "all-youtube=folded", "youtube", true},
		{"/settings", "youtube=folded; all-youtube=open", "youtube", false},
		{"/search", "", "youtube", true},
		{"/search", "", "podcast", true},
		{"/search?q=video", "youtube=folded", "youtube", false},
	} {
		request := httptest.NewRequest(http.MethodGet, test.path, nil)
		request.Header.Set("Cookie", test.cookie)
		response := httptest.NewRecorder()
		l.Handler().ServeHTTP(response, request)
		if match := regexp.MustCompile(`data-fold="` + test.fold + `" (open)?`).FindStringSubmatch(response.Body.String()); match == nil || (match[1] == "open") != test.open {
			t.Errorf("%s with %q: got %q", test.path, test.cookie, match)
		}
	}
}

func TestSidebarOrderIsRemembered(t *testing.T) {
	l, open := testVisits(t)
	open("/r/delta", "")
	get := func(path string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodGet, path, nil)
		for _, c := range cookies {
			request.AddCookie(c)
		}
		response := httptest.NewRecorder()
		l.Handler().ServeHTTP(response, request)
		return response
	}
	order := regexp.MustCompile(`(?s)<div class="order".*?</div>`)
	const liked, title = `aria-current="true">Most Liked<`, `aria-current="true">A–Z<`
	for _, test := range []struct{ value, current, first string }{{"", liked, "delta"}, {"liked", liked, "delta"}, {"title", title, "alpha"}, {"other", liked, "delta"}} {
		cookie := &http.Cookie{Name: "follows", Value: test.value}
		for _, path := range []string{"/", "/settings", "/search?q=story", "/item?id=1", "/item?id=5"} {
			page := get(path, cookie).Body.String()
			shown := order.FindString(page)
			if first := sidebarSub.FindStringSubmatch(page); first == nil || first[1] != test.first || !strings.Contains(shown, test.current) || strings.Count(shown, "aria-current") != 1 {
				t.Errorf("%s with %q: got %q first, and %s", path, test.value, first, shown)
			}
		}
	}

	// A choice goes back to the same page with the rest of its address.
	path := "/r/example/top?day=2026-01-31&unread=1"
	if page := html.UnescapeString(get(path).Body.String()); !strings.Contains(page, `<a href="?day=2026-01-31&follows=title&unread=1" >A–Z</a>`) {
		t.Errorf("got %s", order.FindString(page))
	}
	for _, value := range []string{"title", "liked"} {
		response := get(path + "&follows=" + value)
		cookies := response.Result().Cookies()
		if response.Code != http.StatusSeeOther || response.Header().Get("Location") != path || len(cookies) != 1 || cookies[0].Name != "follows" || cookies[0].Value != value || cookies[0].MaxAge <= 0 {
			t.Errorf("%s: got %d to %q with %v", value, response.Code, response.Header().Get("Location"), cookies)
		}
	}

	// Playlists keep their own order.
	for _, path := range []string{"/queue", "/saved"} {
		if page := get(path).Body.String(); order.MatchString(page) {
			t.Errorf("%s offers an order for what is followed", path)
		}
	}
	l.Do(`DELETE FROM settings WHERE name = 'subreddits'`)
	l.Do(`DELETE FROM items WHERE source = 'reddit'`)
	if page := get("/").Body.String(); order.MatchString(page) {
		t.Error("an order is offered with nothing followed")
	}
}

func TestPlaylistEntriesLinkToTheirChannels(t *testing.T) {
	l := apptest.WithLists(t)
	l.YouTube.Entries["one"] = "unheld"
	l.Sync(false)
	link := func(want string) {
		t.Helper()
		for _, path := range []string{"/playlist?list=mine", "/queue", "/search?q=unheld"} {
			if page := html.UnescapeString(l.Page(path)); !strings.Contains(page, `<b><a href="`+want+`">A channel</a>`) {
				t.Errorf("%s: no link to %s in %s", path, want, page)
			}
		}
	}
	search := "/search?" + url.Values{"in": {"youtube"}, "q": {"A channel"}}.Encode()
	if err := l.Store.SetChannels(t.Context(), map[string]string{store.VideoURL("unheld"): "UCone"}); err != nil {
		t.Fatal(err)
	}
	link(search) // Its page would be missing, as nothing of the channel's is held or followed.
	if err := l.Store.SetFollows(t.Context(), "youtube", []store.Follow{{ID: "UCone", Title: "A channel"}}, true); err != nil {
		t.Fatal(err)
	}
	link("/channel/UCone")
}
