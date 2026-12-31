package web_test

import (
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/store"
	"github.com/maxexcloo/today/internal/web"
)

var pageTitle = regexp.MustCompile(`<title>(.*)</title>`)

// testAddresses has a Reddit post and a Hacker News story with comments, one read video in a
// playlist, and a playlist that isn't on YouTube yet.
func testAddresses(t *testing.T) (l *apptest.Test, get func(path string) (int, string, string)) {
	l = apptest.WithLists(t)
	redlib := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, filepath.Join(apptest.Root(t), "testdata", "thread.html"))
	}))
	t.Cleanup(redlib.Close)
	l.Web = map[string]string{"https://hn.algolia.com/api/v1/items/1": `{}`}
	l.SetRedlib(redlib.URL)
	if err := l.Store.Save(t.Context(),
		store.Item{Source: "reddit", ExternalID: "abc1", Title: "A post", Section: "Example", DiscussionURL: "https://reddit.example/r/Example/comments/abc1/a_post/", At: time.Now()},
		store.Item{Source: "reddit", ExternalID: "abc2", Title: "A profile's post", Section: "u_someone", DiscussionURL: "https://reddit.example/user/someone/comments/abc2/a_post/", At: time.Now()},
	); err != nil {
		t.Fatal(err)
	}
	l.YouTube.Entries["one"] = "video"
	l.Sync(false)
	if err := l.Exec(t.Context(), `INSERT INTO lists (id, service, title) VALUES (90, 'youtube', 'Unsent')`); err != nil {
		t.Fatal(err)
	}
	handler := l.Handler()
	return l, func(path string) (int, string, string) {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		return response.Code, response.Header().Get("Location"), response.Body.String()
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
	handler := l.Handler()
	lists, err := l.Lists(t.Context(), "service = 'karakeep' AND title = 'mine'")
	if err != nil || len(lists) != 1 {
		t.Fatalf("got %v, %v", lists, err)
	}
	return "/lists/" + apptest.Itoa(lists[0].ID), func(path string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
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
	pill   = regexp.MustCompile(`(?s)<nav class="pill".*?</nav>`)
	marked = regexp.MustCompile(`aria-label="(\w+)" title="\w+" aria-current="page"`)
	listed = regexp.MustCompile(`<h2>(\w+)</h2>|<use href="#icon-(briefing|hn|feed|podcast|queue|reddit|save|youtube)"`)
)

func TestHeaderNamesItsPages(t *testing.T) {
	l, _ := testAddresses(t)
	nav := pill.FindString(l.Page("/"))
	for _, name := range []string{"News", "Media", "Saved", "Queue"} {
		if !strings.Contains(nav, `aria-label="`+name+`"`) || !strings.Contains(nav, "</svg><span>"+name+"</span></a>") {
			t.Errorf("no %s in %s", name, nav)
		}
	}
}

// Hide Read stays on from each to the others.
func TestHideReadIsKeptBetweenPages(t *testing.T) {
	l, _ := testAddresses(t)
	links := regexp.MustCompile(`<a href="([^"]*)"`)
	for path, want := range map[string]string{
		"/":                   "/ /youtube /saved /queue",
		"/?hide=read":         "/?hide=read /youtube?unread=1 /saved?unread=1 /queue?unread=1",
		"/hn?unread=1&top=10": "/?hide=read /youtube?unread=1 /saved?unread=1 /queue?unread=1",
		"/youtube?unread=1":   "/?hide=read /youtube?unread=1 /saved?unread=1 /queue?unread=1",
		"/r/example?unread=1": "/?hide=read /youtube?unread=1 /saved?unread=1 /queue?unread=1",
		"/settings":           "/ /youtube /saved /queue",
	} {
		var got []string
		for _, link := range links.FindAllStringSubmatch(pill.FindString(l.Page(path)), -1) {
			got = append(got, link[1])
		}
		if got := strings.Join(got, " "); got != want {
			t.Errorf("%s: got %s, want %s", path, got, want)
		}
	}
}

func TestAddressesShowTheirPages(t *testing.T) {
	l, get := testAddresses(t)
	var karakeep, youtube string
	if err := l.DB.QueryRow(`SELECT (SELECT id FROM lists WHERE service = 'karakeep' AND title = 'mine'), (SELECT id FROM lists WHERE service = 'youtube' AND title = 'mine')`).Scan(&karakeep, &youtube); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{
		"/":                                "Daily Briefing · Today",
		"/hn":                              "Hacker News · Today",
		"/front?day=2026-01-31":            "Hacker News · Today",
		"/item?id=1":                       "A story · Today",
		"/reddit?t=week":                   "Reddit · Today",
		"/r/example":                       "r/example · Today",
		"/r/example/":                      "r/example · Today",
		"/r/EXAMPLE/new":                   "r/EXAMPLE · Today",
		"/r/example/top/?t=week":           "r/example · Today",
		"/r/Example/comments/abc1/a_post/": "A post · Today",
		"/r/Example/comments/abc1/a_post":  "A post · Today",
		"/r/Example/comments/abc1/":        "A post · Today",
		"/item/4":                          "A profile's post · Today",
		"/youtube":                         "YouTube · Today",
		"/playlist?list=mine":              "mine · Today",
		"/lists/90":                        "Unsent · Today",
		"/feeds":                           "Feeds · Today",
		"/saved":                           "Saved · Today",
		"/queue":                           "Queue · Today",
		"/queue/youtube":                   "YouTube Queue · Today",
		"/queue/podcast":                   "Pocket Casts Queue · Today",
		"/queue/in-progress":               "In Progress · Today",
		"/queue/unplayed":                  "Unplayed · Today",
		"/podcasts":                        "Pocket Casts · Today",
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
	if items, err := l.Items(t.Context(), "TRUE"); err != nil || len(items) != 4 {
		t.Errorf("holds %d items, %v", len(items), err)
	}
}

func TestEveryPageOffersHideRead(t *testing.T) {
	l, get := testAddresses(t)
	for path, want := range map[string]string{
		"/": "/?hide=read", "/youtube": "/youtube?unread=1", "/queue": "/queue?unread=1", "/queue/youtube?sort=short": "/queue/youtube?sort=short&unread=1", "/saved/hn": "/saved/hn?unread=1",
		"/playlist?list=mine": "/playlist?list=mine&unread=1", "/search?q=story": "/search?q=story&unread=1",
	} {
		if _, _, page := get(path); !strings.Contains(html.UnescapeString(page), `class="reading" href="`+want+`" aria-label="Hide Read"`) {
			t.Errorf("%s has no Hide Read", path)
		}
	}
	l.Do(`UPDATE items SET read = 1 WHERE source = 'youtube'`)
	if _, _, page := get("/playlist?list=mine&unread=1"); strings.Contains(page, "A video") || !strings.Contains(page, "All Caught Up") || !strings.Contains(page, `href="/playlist?list=mine">Show Read</a>`) {
		t.Errorf("got %s", page)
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
		l.Handler().ServeHTTP(response, request)
		if location := response.Header().Get("Location"); location != want {
			t.Errorf("from %s went to %q", from, location)
		}
	}
}

func TestEveryIconIsDrawn(t *testing.T) {
	l, get := testAddresses(t)
	if err := l.Store.Save(t.Context(),
		store.Item{Source: "feed", ExternalID: "f", Title: "An entry", URL: "https://feed.example/one", At: time.Now()},
		store.Item{Source: "link", ExternalID: "l", Title: "A saved link", URL: "https://link.example/one", At: time.Now()},
		store.Item{Source: "podcast", ExternalID: apptest.UUID(1), Title: "An episode", URL: store.EpisodeURL + apptest.UUID(1), At: time.Now()},
	); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/", "/hn", "/reddit", "/youtube", "/podcasts", "/feeds", "/saved", "/queue", "/queue/youtube", "/queue/podcast", "/playlist?list=mine", "/item?id=1", "/search?q=a", "/settings"} {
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

func TestNewsAndMediaArePagesApart(t *testing.T) {
	l, _ := testAddresses(t)
	l.SetMiniflux("http://127.0.0.1:1")
	saved := store.Item{Source: "link", ExternalID: "saved", Title: "A saved thread", URL: "https://news.ycombinator.com/item?id=7", At: time.Now()}
	if err := l.Store.Save(t.Context(), saved); err != nil {
		t.Fatal(err)
	}
	handler := l.Handler()
	const news, media, both, queue = "briefing feed hn reddit", "podcast youtube", "Media podcast youtube News briefing feed hn reddit", "queue podcast youtube"
	list := apptest.Itoa(l.ListOf("karakeep", "mine").ID)
	for path, want := range map[string][2]string{
		"/":                                {"News", news},
		"/hn":                              {"News", news},
		"/front?day=2026-01-31":            {"News", news},
		"/feeds":                           {"News", news},
		"/reddit?t=week":                   {"News", news},
		"/r/example":                       {"News", news},
		"/item?id=1":                       {"News", news},
		"/item?id=5":                       {"News", news}, // Not Found
		"/item?id=7":                       {"News", news}, // A Saved Link
		"/r/Example/comments/abc1/a_post/": {"News", news},
		"/youtube":                         {"Media", media},
		"/saved":                           {"Saved", "save"},
		"/lists/" + list:                   {"Saved", "save"},
		"/lists/" + list + "/rename":       {"Saved", "save"},
		"/settings":                        {"", both},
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
		for _, match := range listed.FindAllStringSubmatch(apptest.Sidebar.FindString(page), -1) {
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
		"/hn":                              "list",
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
	if strings.Count(page, `class="tile `) != 1 || strings.Contains(page, `class="card `) || !strings.Contains(page, `<img src="https://i.ytimg.com/vi/video/hq720.jpg" alt="" />`) || strings.Contains(page, "data-video") {
		t.Errorf("got %s", page)
	}
}

func TestViewsAreRememberedForEachGroup(t *testing.T) {
	karakeepList, open := testViews(t)
	groups := map[string][]string{
		"hn":      {"/hn", "/front?day=2026-01-31", "/saved/hn"},
		"reddit":  {"/reddit?t=week", "/r/example", "/saved/reddit"},
		"youtube": {"/youtube", "/queue/youtube", "/playlist?list=mine"},
		"queue":   {"/queue"},
		"podcast": {"/podcasts", "/queue/podcast", "/queue/in-progress", "/queue/unplayed", "/saved/podcast"},
		"stremio": {"/tv", "/queue/stremio"},
		"saved":   {"/feeds", "/saved", "/saved/feed", "/saved/karakeep", "/saved/unsorted", karakeepList, "/search?q=story"},
	}
	unchosen := map[string]string{}
	for _, pages := range groups {
		for _, path := range pages {
			unchosen[path] = shownView(open(path).Body.String())
		}
	}
	for group, pages := range groups {
		for _, chosen := range []string{"cards", "list", "thumbnails"} {
			var cookies []*http.Cookie // The same from every page of the group.
			for _, path := range pages {
				join := "?"
				if strings.Contains(path, "?") {
					join = "&"
				}
				response := open(path + join + "view=" + chosen)
				cookies = response.Result().Cookies()
				if response.Code != http.StatusSeeOther || response.Header().Get("Location") != path || len(cookies) != 1 || cookies[0].Name != "view-"+group || cookies[0].Value != chosen {
					t.Fatalf("%s as %s: got %d to %q with %v", path, chosen, response.Code, response.Header().Get("Location"), cookies)
				}
			}
			for other, pages := range groups {
				for _, path := range pages {
					want := chosen
					if group == "podcast" && want == "list" {
						want = "episodes"
					}
					if other != group {
						want = unchosen[path]
					}
					if got := shownView(open(path, cookies...).Body.String()); got != want {
						t.Errorf("%s is %q with %s as %s", path, got, group, chosen)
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
		for path, want := range map[string]string{"/hn": test.hackerNews, "/item?id=1": test.hackerNews, "/reddit": test.reddit, "/r/example": test.reddit} {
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
		for _, s := range web.Settings {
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
		"/":                "Zoom Width Theme Colour",
		"/hn":              "View Zoom Width Theme Colour",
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

func TestHackerNewsRowsLeadWithTheirNumbers(t *testing.T) {
	l := apptest.WithLists(t)
	if err := l.Store.Save(t.Context(),
		store.Item{Source: "hn", ExternalID: "7", Title: "A busy story", URL: "https://busy.example/one", Points: 1200, Comments: 100, At: time.Now()},
		store.Item{Source: "hn", ExternalID: "8", Title: "A video story", URL: "https://www.youtube.com/watch?v=other", Points: 1, Comments: 1, At: store.Midnight(time.Now()).AddDate(0, 0, -1)},
	); err != nil {
		t.Fatal(err)
	}
	page := l.Page("/hn")
	row := func(title string) string {
		for _, each := range regexp.MustCompile(`(?s)<article.*?</article>`).FindAllString(page, -1) {
			if strings.Contains(each, ">"+title+"</a>") {
				return each
			}
		}
		t.Fatalf("no %q in %s", title, page)
		return ""
	}
	busy, quiet := row("A busy story"), row("A story")
	at := -1
	for _, part := range []string{
		`/save"`, `<a class="comments" href="/item?id=7" target="_blank" rel="noopener" title="100 Comments, 1,200 Points, Top 10" aria-label="100 Comments, 1,200 Points, Top 10">`,
		`<span class="numbers top-10">`, `>100</span>`, `>1,200</span>`, `</a>`, `class="title" href="https://busy.example/one"`, `>busy.example</a>)`,
		`<time `, `/rating"`, `title="Like"`, `#icon-thumb-up`, `title="Dislike"`, `#icon-thumb-down`,
	} {
		next := strings.Index(busy, part)
		if next <= at {
			t.Errorf("%s is missing or out of place in %s", part, busy)
		}
		at = next
	}
	if strings.Contains(quiet, "top-") || !strings.Contains(quiet, `title="0 Comments, 0 Points"`) {
		t.Errorf("got %s", quiet)
	}
	if strings.Contains(page, `class="number"`) || strings.Contains(busy, `/watch"`) || !strings.Contains(row("A video story"), `/watch"`) {
		t.Error("a row has a number, or only a video lacks Queue")
	}
	if !regexp.MustCompile(`(?s)<h2>.*Today</h2>.*<h2>.*Yesterday</h2>`).MatchString(page) {
		t.Error("the days aren't named")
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

func TestEveryPageHasOneHeading(t *testing.T) {
	l := apptest.WithPages(t)
	mine := "/lists/" + apptest.Itoa(l.ListOf("karakeep", "mine").ID)
	heading := regexp.MustCompile(`(?s)<h1([^>]*)>(.*?)</h1>`)
	for path, want := range map[string]string{
		"/": "Daily Briefing", "/hn": "Hacker News", "/feeds": "Feeds", "/item?id=99999": "Not Found", "/podcasts": "Pocket Casts", "/queue": "Queue", "/queue/playlist": "Today",
		"/queue/unplayed": "Unplayed", "/r/one": "r/one", "/reddit": "Reddit", "/saved": "Saved", "/search": "Search", "/search?q=story": "Search: story",
		"/settings": "Settings", "/youtube": "YouTube", mine: "mine", mine + "/delete": "Delete mine", mine + "/rename": "Rename mine",
	} {
		_, page, _ := strings.Cut(l.Page(path), "<main")
		found := heading.FindAllStringSubmatch(page, -1)
		if len(found) != 1 || found[0][2] != want {
			t.Errorf("%s: got %q, want %q", path, found, want)
		}
	}
}

func TestStoriesAreFoundWhereverTheyAre(t *testing.T) {
	l := apptest.New(t)
	var items []store.Item
	for n := range 250 {
		id := apptest.Itoa(int64(n))
		items = append(items, store.Item{Source: "reddit", ExternalID: id, Title: "A post", Section: "one", URL: "https://example.com/" + id, Points: 1000 - n, At: store.Midnight(time.Now())})
	}
	if err := l.Store.Save(t.Context(), items...); err != nil {
		t.Fatal(err)
	}
	posts, err := l.Items(t.Context(), "points = 780 OR points = 995") // The 221st and the sixth.
	if err != nil || len(posts) != 2 {
		t.Fatal(len(posts), err)
	}
	late, early := posts[0], posts[1]
	if late.Points > early.Points {
		late, early = early, late
	}
	leads := func(from, want string) {
		t.Helper()
		response := httptest.NewRecorder()
		l.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, from, nil))
		if got := response.Header().Get("Location"); response.Code != http.StatusSeeOther || got != want {
			t.Errorf("%s: got %d to %s, want %s", from, response.Code, got, want)
		}
	}
	leads("/reddit?at="+apptest.Itoa(late.ID), "/reddit?from=200")
	leads("/reddit?from=100&at="+apptest.Itoa(early.ID), "/reddit")
	leads("/reddit?from=100&at=nothing", "/reddit?from=100")
	// Reading most of those before it moves it to an earlier page of what is unread.
	if err := l.Exec(t.Context(), `UPDATE items SET read = 1 WHERE points > 850`); err != nil {
		t.Fatal(err)
	}
	leads("/reddit?unread=1&from=200&at="+apptest.Itoa(late.ID), "/reddit?unread=1")
	leads("/reddit?from=100&at="+apptest.Itoa(late.ID), "/reddit?from=200")
}
