package main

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
)

var pageTitle = regexp.MustCompile(`<title>(.*)</title>`)

// testAddresses has a Reddit post and a Hacker News story with comments, one read video in a
// playlist, and a playlist that isn't on YouTube yet.
func testAddresses(t *testing.T) (l listsTest, get func(path string) (int, string, string)) {
	l = testLists(t)
	redlib := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, "testdata/thread.html")
	}))
	t.Cleanup(redlib.Close)
	l.app.client = &http.Client{Transport: testWeb{"https://hn.algolia.com/api/v1/items/1": `{}`}}
	l.app.redlib = testRedlib
	l.app.redlib.client, l.app.redlib.url = redlib.Client(), redlib.URL
	if err := l.app.store.save(t.Context(),
		item{Source: "reddit", ExternalID: "abc1", Title: "A post", Section: "Example", DiscussionURL: "https://reddit.example/r/Example/comments/abc1/a_post/", At: time.Now()},
		item{Source: "reddit", ExternalID: "abc2", Title: "A profile's post", Section: "u_someone", DiscussionURL: "https://reddit.example/user/someone/comments/abc2/a_post/", At: time.Now()},
	); err != nil {
		t.Fatal(err)
	}
	l.youtube.entries["one"] = "video"
	l.sync(false)
	if err := l.app.store.exec(t.Context(), `INSERT INTO lists (id, service, title) VALUES (90, 'youtube', 'Unsent')`); err != nil {
		t.Fatal(err)
	}
	handler := l.app.handler()
	return l, func(path string) (int, string, string) {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		return response.Code, response.Header().Get("Location"), response.Body.String()
	}
}

func TestAddressesShowTheirPages(t *testing.T) {
	l, get := testAddresses(t)
	var karakeep, youtube string
	if err := l.app.store.db.QueryRow(`SELECT (SELECT id FROM lists WHERE service = 'karakeep' AND title = 'mine'), (SELECT id FROM lists WHERE service = 'youtube' AND title = 'mine')`).Scan(&karakeep, &youtube); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{
		"/":                                "Hacker News · Today",
		"/front?day=2026-01-31":            "Hacker News · Today",
		"/item?id=1":                       "A story",
		"/reddit?t=week":                   "Reddit · Today",
		"/r/example":                       "r/example · Today",
		"/r/example/":                      "r/example · Today",
		"/r/EXAMPLE/new":                   "r/EXAMPLE · Today",
		"/r/example/top/?t=week":           "r/example · Today",
		"/r/Example/comments/abc1/a_post/": "A post",
		"/r/Example/comments/abc1/a_post":  "A post",
		"/r/Example/comments/abc1/":        "A post",
		"/item/4":                          "A profile's post",
		"/youtube":                         "YouTube · Today",
		"/playlist?list=mine":              "mine · Today",
		"/lists/90":                        "Unsent · Today",
		"/feeds":                           "Feeds · Today",
		"/saved":                           "Saved · Today",
		"/queue":                           "Queue · Today",
		"/queue/youtube":                   "YouTube Queue · Today",
		"/queue/podcast":                   "Pocket Casts Queue · Today",
		"/queue/up-next":                   "Up Next · Today",
		"/podcasts":                        "Podcasts · Today",
		"/queue/playlist":                  "Today Playlist · Today",
		"/lists/90/delete":                 "Delete Unsent · Today",
		"/lists/90/rename":                 "Rename Unsent · Today",
		"/lists/" + karakeep + "?sort=old": "mine · Today",
		"/search?q=story":                  "Search: story · Today",
	} {
		code, _, page := get(path)
		title := pageTitle.FindStringSubmatch(page)
		if code != http.StatusOK || title == nil || html.UnescapeString(title[1]) != want {
			t.Errorf("%s: got %d, %q", path, code, title)
		}
	}
	for path, want := range map[string]string{
		"/r/Example/comments/abc1":    "/r/Example/comments/abc1/",
		"/lists/" + youtube:           "/playlist?list=mine",
		"/playlist?list=behind-queue": "/queue/playlist",
	} {
		if code, location, _ := get(path); code < 300 || code >= 400 || location != want {
			t.Errorf("%s: got %d to %q", path, code, location)
		}
	}
	for path, original := range map[string]string{
		"/item?id=5":                       "https://news.ycombinator.com/item?id=5",
		"/r/other/comments/zzz9/a_thread/": "https://reddit.example/r/other/comments/zzz9/a_thread/",
		"/item":                            "",
		"/item?id=x":                       "",
		"/item/1":                          "",
		"/item/99":                         "",
		"/lists/99":                        "",
		"/playlist":                        "",
		"/playlist?list=other":             "",
		"/r/example/hot":                   "",
	} {
		if code, _, page := get(path); code != http.StatusNotFound || !strings.Contains(page, original) || original == "" && strings.Contains(page, "Original") {
			t.Errorf("%s: got %d %s", path, code, page)
		}
	}
	if items, err := l.app.store.items(t.Context(), "TRUE"); err != nil || len(items) != 4 {
		t.Errorf("holds %d items, %v", len(items), err)
	}
}

func TestViewsLinkToShortAddresses(t *testing.T) {
	playlist := &list{ID: 7, Service: "youtube", Remote: "PL_1"}
	for _, test := range []struct{ got, want string }{
		{view{Source: "hn", Sort: "top", Top: "10"}.With("unread", "1"), "/?sort=top&top=10&unread=1"},
		{view{Source: "hn"}.With("day", "2026-01-31"), "/front?day=2026-01-31"},
		{view{Source: "hn", Day: "2026-01-31", Top: "10"}.With("source", "youtube"), "/youtube?day=2026-01-31"},
		{view{Source: "reddit", Sort: "top"}.With("period", "week"), "/reddit?sort=top&t=week"},
		{view{Source: "reddit", Sort: "top", Period: "week"}.With("reddit", "one"), "/r/one/top?t=week"},
		{view{Source: "reddit", Sub: "one"}.With("sort", "new"), "/r/one/new"},
		{view{Source: "reddit", Sub: "one", Sort: "new", Period: "week"}.With("sort", ""), "/r/one/top?t=week"},
		{view{Source: "reddit", Sub: "one", Sort: "new", Period: "week"}.With("source", "hn"), "/"},
		{view{Source: "list", List: playlist}.With("source", "reddit"), "/reddit"},
		{view{List: playlist, Sort: "old"}.address(), "/playlist?list=PL_1&sort=old"},
		{view{List: playlist, Sort: "new"}.address(), "/playlist?list=PL_1&sort=new"},
		{view{Source: "queue", Sort: "new"}.address(), "/queue"},
		{view{Source: "own", Sort: "new"}.address(), "/queue/playlist"},
		{view{Source: "queue", Queued: "youtube", Sort: "old"}.address(), "/queue/youtube?sort=old"},
		{view{List: &list{ID: 7, Service: "youtube"}}.address(), "/lists/7"},
		{view{List: &list{ID: 9, Service: "podcast", Remote: "one"}, Sort: "new"}.address(), "/lists/9?sort=new"},
		{view{Source: "podcast"}.With("day", "2026-01-31"), "/podcasts?day=2026-01-31"},
		{view{Source: "upnext", Sort: "old"}.address(), "/queue/up-next?sort=old"},
		{view{List: &list{ID: 8, Service: "karakeep"}, Sort: "old"}.address(), "/lists/8?sort=old"},
	} {
		if test.got != test.want {
			t.Errorf("got %s, want %s", test.got, test.want)
		}
	}
}

func TestPlaylistsDoNotOfferHideRead(t *testing.T) {
	_, get := testAddresses(t)
	if _, _, page := get("/playlist?list=mine"); strings.Contains(page, "Hide Read") || !strings.Contains(page, "A video") {
		t.Errorf("got %s", page)
	}
	if _, _, page := get("/youtube"); !strings.Contains(page, `href="/youtube?unread=1"`) {
		t.Error("YouTube has no Hide Read")
	}
}

func TestFormsReturnToTheirPage(t *testing.T) {
	l, _ := testAddresses(t)
	for from, want := range map[string]string{
		"http://example.com/r/Example/comments/abc1/a_post/": "/r/Example/comments/abc1/a_post/#1",
		"http://example.com/item?id=1":                       "/item?id=1#1",
		"https://elsewhere.example/r/one":                    "/#1",
	} {
		request := httptest.NewRequest(http.MethodPost, "/item/1/rating", strings.NewReader(url.Values{"value": {"1"}}.Encode()))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		request.Header.Set("Referer", from)
		response := httptest.NewRecorder()
		l.app.handler().ServeHTTP(response, request)
		if location := response.Header().Get("Location"); location != want {
			t.Errorf("from %s went to %q", from, location)
		}
	}
}

func TestEveryIconIsDrawn(t *testing.T) {
	l, get := testAddresses(t)
	if err := l.app.store.save(t.Context(),
		item{Source: "feed", ExternalID: "f", Title: "An entry", URL: "https://feed.example/one", At: time.Now()},
		item{Source: "link", ExternalID: "l", Title: "A saved link", URL: "https://link.example/one", At: time.Now()},
		item{Source: "podcast", ExternalID: uuid(1), Title: "An episode", URL: episodeURL + uuid(1), At: time.Now()},
	); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/", "/reddit", "/youtube", "/podcasts", "/feeds", "/saved", "/queue", "/queue/youtube", "/queue/podcast", "/playlist?list=mine", "/item?id=1", "/search?q=a"} {
		_, _, page := get(path)
		for _, used := range regexp.MustCompile(`<use href="#([^"]*)"`).FindAllStringSubmatch(page, -1) {
			if !strings.Contains(page, `<symbol id="`+used[1]+`"`) {
				t.Errorf("%s uses %q, which isn't drawn", path, used[1])
			}
		}
		if strings.Contains(page, "<title></title>") {
			t.Errorf("%s has a source icon without a name", path)
		}
	}
}

var (
	bodyClass  = regexp.MustCompile(`<body class="([^"]*)">`)
	settingRow = regexp.MustCompile(`(?s)<div class="setting [a-z]*" role="group" aria-label="(\w+)">(.*?</div>)`)
	viewLink   = regexp.MustCompile(`<a href="([^"]*)" (aria-current="true")?><svg aria-hidden="true"><use href="#icon-(cards|list|thumbnails)" /></svg>(\w+)</a>`)
)

// testViews has a page of each group, with a way to open one with cookies.
func testViews(t *testing.T) (karakeepList string, open func(path string, cookies ...*http.Cookie) *httptest.ResponseRecorder) {
	l, _ := testAddresses(t)
	handler := l.app.handler()
	lists, err := l.app.store.lists(t.Context(), "service = 'karakeep' AND title = 'mine'")
	if err != nil || len(lists) != 1 {
		t.Fatalf("got %v, %v", lists, err)
	}
	return "/lists/" + itoa(lists[0].ID), func(path string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodGet, path, nil)
		for _, c := range cookies {
			request.AddCookie(c)
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response
	}
}

// shownLook is the page's view, zoom, width, theme and colour.
func shownLook(page string) string {
	if class := bodyClass.FindStringSubmatch(page); class != nil {
		return class[1]
	}
	return ""
}

func shownView(page string) string {
	name, _, _ := strings.Cut(shownLook(page), " ")
	return name
}

var (
	pill    = regexp.MustCompile(`(?s)<nav class="pill".*?</nav>`)
	marked  = regexp.MustCompile(`aria-label="(\w+)" title="\w+" aria-current="page"`)
	sidebar = regexp.MustCompile(`(?s)<nav aria-label="(?:Sources|Queue)">.*?</nav>`)
	listed  = regexp.MustCompile(`<h2>(\w+)</h2>|<use href="#icon-(hn|feed|podcast|queue|reddit|youtube)"`)
)

func TestNewsAndMediaArePagesApart(t *testing.T) {
	l, _ := testAddresses(t)
	l.app.miniflux = &miniflux{}
	saved := item{Source: "link", ExternalID: "saved", Title: "A saved thread", URL: "https://news.ycombinator.com/item?id=7", At: time.Now()}
	if err := l.app.store.save(t.Context(), saved); err != nil {
		t.Fatal(err)
	}
	handler := l.app.handler()
	const news, media, both, queue = "hn feed reddit", "podcast youtube", "Media podcast youtube News hn feed reddit", "queue youtube podcast"
	for path, want := range map[string][2]string{
		"/":                                {"News", news},
		"/front?day=2026-01-31":            {"News", news},
		"/feeds":                           {"News", news},
		"/reddit?t=week":                   {"News", news},
		"/r/example":                       {"News", news},
		"/item?id=1":                       {"News", news},
		"/item?id=5":                       {"News", news}, // Not Found
		"/item?id=7":                       {"News", news}, // A Saved Link
		"/r/Example/comments/abc1/a_post/": {"News", news},
		"/youtube":                         {"Media", media},
		"/saved":                           {"Saved", both},
		"/queue":                           {"Queue", queue},
		"/queue/youtube":                   {"Queue", queue},
		"/queue/playlist":                  {"Queue", queue},
		"/playlist?list=mine":              {"Queue", queue},
		"/lists/90/rename":                 {"Queue", queue},
		"/search?q=story":                  {"", both},
	} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		page := response.Body.String()
		var on, names []string
		for _, match := range marked.FindAllStringSubmatch(pill.FindString(page), -1) {
			on = append(on, match[1])
		}
		for _, match := range listed.FindAllStringSubmatch(sidebar.FindString(page), -1) {
			names = append(names, match[1]+match[2])
		}
		if got := [2]string{strings.Join(on, " "), strings.Join(names, " ")}; got != want {
			t.Errorf("%s: got %q, want %q", path, got, want)
		}
	}
}

func TestPagesOpenAsTheirSourceDoes(t *testing.T) {
	karakeepList, open := testViews(t)
	for path, want := range map[string]string{
		"/":                                "list",
		"/front?day=2026-01-31":            "list",
		"/item?id=1":                       "list",
		"/item?id=5":                       "list", // Not Found
		"/reddit":                          "cards",
		"/r/example":                       "cards",
		"/r/Example/comments/abc1/a_post/": "cards",
		"/r/other/comments/zzz9/a_thread/": "cards", // Not Found
		"/youtube":                         "thumbnails",
		"/queue":                           "thumbnails",
		"/queue/youtube":                   "thumbnails",
		"/queue/playlist":                  "thumbnails",
		"/playlist?list=mine":              "thumbnails",
		"/lists/90":                        "thumbnails",
		"/lists/90/rename":                 "cards",
		"/feeds":                           "cards",
		"/saved":                           "cards",
		karakeepList:                       "cards",
		"/search?q=story":                  "cards",
	} {
		if got := shownView(open(path, &http.Cookie{Name: "view", Value: "list"}).Body.String()); got != want {
			t.Errorf("%s opens as %q, want %q", path, got, want)
		}
	}
	page := open("/youtube").Body.String()
	if strings.Count(page, `class="tile `) != 1 || strings.Contains(page, `class="card `) || !strings.Contains(page, `<img src="https://i.ytimg.com/vi/video/hq720.jpg" alt="" loading="lazy" />`) || strings.Contains(page, "data-video") {
		t.Errorf("got %s", page)
	}
}

func TestViewsAreRememberedForEachGroup(t *testing.T) {
	karakeepList, open := testViews(t)
	groups := map[string][]string{
		"hn":      {"/", "/front?day=2026-01-31"},
		"reddit":  {"/reddit?t=week", "/r/example"},
		"youtube": {"/youtube", "/queue", "/queue/youtube", "/playlist?list=mine"},
		"saved":   {"/feeds", "/saved", karakeepList, "/search?q=story"},
	}
	for group, pages := range groups {
		for _, chosen := range []string{"cards", "list", "thumbnails"} {
			for _, path := range pages {
				join := "?"
				if strings.Contains(path, "?") {
					join = "&"
				}
				response := open(path + join + "view=" + chosen)
				cookies := response.Result().Cookies()
				if response.Code != http.StatusSeeOther || response.Header().Get("Location") != path || len(cookies) != 1 || cookies[0].Name != "view-"+group || cookies[0].Value != chosen {
					t.Fatalf("%s as %s: got %d to %q with %v", path, chosen, response.Code, response.Header().Get("Location"), cookies)
				}
				for other, pages := range groups {
					for _, path := range pages {
						want := chosen
						if other != group {
							want = shownView(open(path).Body.String())
						}
						if got := shownView(open(path, cookies...).Body.String()); got != want {
							t.Errorf("%s is %q with %s as %s", path, got, group, chosen)
						}
					}
				}
			}
		}
	}
	if response := open("/youtube?view=other"); response.Code != http.StatusOK || shownView(response.Body.String()) != "thumbnails" {
		t.Error("an unknown view was chosen")
	}
}

func TestViewMenuOffersWhatThePageCanShow(t *testing.T) {
	_, open := testViews(t)
	grid := []string{"cards", "list", "thumbnails"}
	for path, test := range map[string]struct {
		current string
		offered []string
	}{
		"/reddit?t=week":                   {"thumbnails", grid},
		"/youtube?unread=1":                {"thumbnails", grid},
		"/r/Example/comments/abc1/a_post/": {"cards", grid[:2]},
		"/item?id=1":                       {"list", grid[:2]},
		"/item?id=5":                       {"list", grid[:2]},
		"/lists/90/delete":                 {"cards", grid[:2]},
		"/lists/90/rename":                 {"cards", grid[:2]},
	} {
		var cookies []*http.Cookie
		for _, group := range []string{"hn", "reddit", "youtube", "saved"} {
			cookies = append(cookies, &http.Cookie{Name: "view-" + group, Value: "thumbnails"})
		}
		page := open(path, cookies...).Body.String()
		links := viewLink.FindAllStringSubmatch(page, -1)
		if len(links) != len(test.offered) {
			t.Errorf("%s offers %q", path, links)
			continue
		}
		for n, link := range links {
			to, err := url.Parse(html.UnescapeString(link[1]))
			if err != nil || to.Path != "" || to.Query().Get("view") != test.offered[n] || link[3] != test.offered[n] || strings.ToLower(link[4]) != test.offered[n] || (link[2] != "") != (test.offered[n] == test.current) {
				t.Errorf("%s offers %q", path, link)
			}
			from, _ := url.Parse(path)
			for name := range from.Query() {
				if to.Query().Get(name) != from.Query().Get(name) {
					t.Errorf("%s loses %s in %s", path, name, link[1])
				}
			}
		}
		if !strings.Contains(page, `popovertarget="views" aria-label="View" title="View"><svg aria-hidden="true"><use href="#icon-settings"`) || shownView(page) != test.current {
			t.Errorf("%s isn't shown as %s", path, test.current)
		}
	}
	if response := open("/item?id=1&view=thumbnails"); response.Code != http.StatusOK || len(response.Result().Cookies()) != 0 {
		t.Error("a thread took a view it can't have")
	}
}

func TestLooksAreRemembered(t *testing.T) {
	_, open := testViews(t)
	for _, test := range []struct{ choice, cookie, hackerNews, reddit string }{
		{"", "", "list zoom-100 fixed automatic orange", "cards zoom-100 fixed automatic red"},
		{"zoom=75", "zoom-reddit", "list zoom-100 fixed automatic orange", "cards zoom-75 fixed automatic red"},
		{"zoom=150", "zoom-reddit", "list zoom-100 fixed automatic orange", "cards zoom-150 fixed automatic red"},
		{"width=full", "width", "list zoom-100 full automatic orange", "cards zoom-100 full automatic red"},
		{"theme=light", "theme", "list zoom-100 fixed light orange", "cards zoom-100 fixed light red"},
		{"theme=dark", "theme", "list zoom-100 fixed dark orange", "cards zoom-100 fixed dark red"},
		{"colour=red", "colour", "list zoom-100 fixed automatic red", "cards zoom-100 fixed automatic red"},
		{"colour=orange", "colour", "list zoom-100 fixed automatic orange", "cards zoom-100 fixed automatic orange"},
		{"colour=green", "colour", "list zoom-100 fixed automatic green", "cards zoom-100 fixed automatic green"},
		{"colour=blue", "colour", "list zoom-100 fixed automatic blue", "cards zoom-100 fixed automatic blue"},
		{"colour=purple", "colour", "list zoom-100 fixed automatic purple", "cards zoom-100 fixed automatic purple"},
	} {
		var cookies []*http.Cookie
		if test.choice != "" {
			response := open("/reddit?sort=top&t=week&" + test.choice)
			cookies = response.Result().Cookies()
			if response.Code != http.StatusSeeOther || response.Header().Get("Location") != "/reddit?sort=top&t=week" || len(cookies) != 1 || cookies[0].Name != test.cookie {
				t.Fatalf("%s: got %d to %q with %v", test.choice, response.Code, response.Header().Get("Location"), cookies)
			}
		}
		for path, want := range map[string]string{"/": test.hackerNews, "/item?id=1": test.hackerNews, "/reddit": test.reddit, "/r/example": test.reddit} {
			if got := shownLook(open(path, cookies...).Body.String()); got != want {
				t.Errorf("%s with %q is %q, want %q", path, test.choice, got, want)
			}
		}
	}
}

func TestUnknownLooksAreIgnored(t *testing.T) {
	_, open := testViews(t)
	want := "cards zoom-100 fixed automatic red"
	for _, value := range []string{"", "other", "Full", "1000", `"><script>`} {
		var cookies []*http.Cookie
		query := url.Values{}
		for _, s := range settings {
			name := s.Name
			if s.Each {
				name += "-reddit"
			}
			cookies = append(cookies, &http.Cookie{Name: name, Value: value})
			query.Set(s.Name, value)
		}
		response := open("/reddit?"+query.Encode(), cookies...)
		if got := shownLook(response.Body.String()); response.Code != http.StatusOK || got != want || len(response.Result().Cookies()) != 0 {
			t.Errorf("%q: got %d, %q", value, response.Code, got)
		}
	}
}

func TestMenuOffersWhatChangesThePage(t *testing.T) {
	_, open := testViews(t)
	for path, want := range map[string]string{
		"/":                "View Zoom Width Theme Colour",
		"/item?id=1":       "View Zoom Width Theme Colour",
		"/search":          "View Zoom Width Theme Colour",
		"/item?id=5":       "View Width Theme Colour", // Not Found
		"/lists/90/rename": "View Width Theme Colour",
	} {
		var names []string
		// Where there is nothing to zoom, a zoom chosen elsewhere doesn't apply.
		page := open(path, &http.Cookie{Name: "zoom-hn", Value: "100"}, &http.Cookie{Name: "zoom-youtube", Value: "150"}).Body.String()
		for _, row := range settingRow.FindAllStringSubmatch(page, -1) {
			names = append(names, row[1])
			if current := strings.Count(row[2], `aria-current="true"`); row[1] != "Zoom" && current != 1 {
				t.Errorf("%s marks %d of %s", path, current, row[1])
			}
		}
		if got := strings.Join(names, " "); got != want || !strings.Contains(shownLook(page), " zoom-100 ") {
			t.Errorf("%s offers %q as %q", path, got, shownLook(page))
		}
	}
}

func TestZoomStopsAtItsEnds(t *testing.T) {
	_, open := testViews(t)
	for zoom, want := range map[string][2]string{"75": {"", "100"}, "100": {"75", "125"}, "125": {"100", "150"}, "150": {"125", ""}} {
		page := open("/r/example/top?t=week", &http.Cookie{Name: "zoom-reddit", Value: zoom}).Body.String()
		if !strings.Contains(page, "<output>"+zoom+"%</output>") {
			t.Errorf("%s%% isn't shown", zoom)
		}
		for n, name := range []string{"Zoom Out", "Zoom In"} {
			link := `<a href="?t=week&amp;zoom=` + want[n] + `" aria-label="` + name + `"`
			if want[n] == "" {
				link = `<a role="link" aria-disabled="true" aria-label="` + name + `"`
			}
			if !strings.Contains(page, link) {
				t.Errorf("at %s%% there is no %s", zoom, link)
			}
		}
	}
}

var sideLink = regexp.MustCompile(`<a href="([^"]*)" (?:title="[^"]*" )? ?(aria-current="page")?>(?:<span><svg aria-hidden="true"><use href="#icon-\w+" /></svg>)?([^<]*)(?:</span>)? <small>(\d+)</small></a>`)

func TestQueueListsPlaylistsInItsSidebar(t *testing.T) {
	l, _ := testAddresses(t)
	l.watch("2", "later")
	if err := l.app.store.save(t.Context(), item{Source: "youtube", ExternalID: "5", Title: "Another video", URL: videoURL("another"), At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	l.watch("5", "later")
	unsent := itoa(l.list("Unsent").ID)
	want := []string{"/queue Everything 2", "/queue/youtube YouTube 2", "/queue/playlist Today 2", "/playlist?list=mine mine 1", "/lists/" + unsent + " Unsent 0"}
	handler := l.app.handler()
	for path, current := range map[string]string{
		"/queue":                        "Everything",
		"/queue/youtube":                "YouTube",
		"/queue/playlist":               "Today",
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
			side := sidebar.FindString(page)
			list, after, _ := strings.Cut(side, "</details>")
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
			if under := current != "Everything" && current != "YouTube"; strings.Contains(after, ">"+current+" <small>") != under {
				t.Errorf("%s: got %s after the list", path, after)
			}
			if strings.Contains(page, `aria-label="Playlists"><a`) {
				t.Errorf("%s still has a row of playlists", path)
			}
		}
	}
}

func TestOldAddressesAreGone(t *testing.T) {
	_, get := testAddresses(t)
	for _, path := range []string{"/bookmarked", "/later", "/later/playlist"} {
		if code, _, _ := get(path); code != http.StatusNotFound {
			t.Errorf("%s gave %d", path, code)
		}
	}
}
