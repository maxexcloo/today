package web_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
)

// withGroups has something in each of Stremio's groups: WithStremio's, a watched film and what isn't out yet.
func withGroups(t *testing.T) (*apptest.Test, *apptest.Stremio) {
	l, c := apptest.WithStremio(t)
	now := time.Now()
	c.Library = append(c.Library,
		apptest.StremioTitle("movie", "tt301", "An Old Film", 20, integration.Object{"timesWatched": 1}),
		apptest.StremioTitle("movie", "tt302", "A Coming Film", 12),
		apptest.StremioTitle("series", "tt400", "Midway", 2, integration.Object{"timeOffset": 5, "duration": 10, "video_id": "tt400:1:2"}))
	c.Films["tt302"] = now.AddDate(2, 0, 0).UTC().Format("2006-01-02T00:00:00.000Z")
	c.Videos["tt200"] = []string{apptest.StremioVideo("tt200", 2, "Later", now.AddDate(0, 0, 9)), apptest.StremioVideo("tt200", 1, "Soon", now.Add(time.Second*3600*30))}
	c.Videos["tt400"] = []string{apptest.StremioVideo("tt400", 1, "Last Week", now.AddDate(0, 0, -7))}
	l.Shows(false)
	return l, c
}

func TestTVPage(t *testing.T) {
	l, _ := withGroups(t)
	page := l.Page("/tv")
	checkMarkup(t, "/tv", page)
	// It opens with some of each, under a heading that leads to all of it.
	_, rows, _ := strings.Cut(page, "<main")
	for n, group := range []struct {
		path, label string
		titles      []string
	}{
		{"/tv/continue-watching", "Continue Watching", []string{"A Film", "Midway"}},
		{"/tv/new-episodes", "New Episodes", []string{"S01E02 · Second", "S01E01 · Pilot", "S01E01 · Last Week"}},
		{"/tv/upcoming", "Upcoming", []string{"S01E01 · Soon", "S01E02 · Later", "A Coming Film"}},
		{"/tv/shows", "Shows", []string{"A Show", "Midway", "A Series"}},
		{"/tv/films", "Films", []string{"A Film", "A Coming Film", "An Old Film"}},
	} {
		parts := strings.Split(rows, "<h2>")
		opening := group.titles
		if group.label == "Upcoming" {
			opening = []string{"S01E01 · Soon", "A Coming Film"} // Each show once, by what is next.
		}
		if row := parts[n+1]; !strings.HasPrefix(row, `<a href="`+group.path+`">`+group.label+`<`) || !slices.Equal(pageTitles(row), opening) {
			t.Errorf("%s: got %q in %s", group.label, pageTitles(row), row)
		}
		own := l.Page(group.path)
		checkMarkup(t, group.path, own)
		if got := pageTitles(own); !slices.Equal(got, group.titles) || !strings.Contains(own, "<title>"+group.label+" · Today</title>") {
			t.Errorf("%s: got %q", group.path, got)
		}
		for path, current := range map[string]string{"/tv": "", group.path: `aria-current="page"`, "/youtube": ""} {
			want := fmt.Sprintf(`<a href="%s"  %s>%s <small>%d</small>`, group.path, current, group.label, len(group.titles))
			if side := apptest.Sidebar.FindString(l.Page(path)); !strings.Contains(side, want) {
				t.Errorf("%s: no %s in %s", path, want, side)
			}
		}
	}
	for _, want := range []string{
		"<title>Stremio · Today</title>", `<body class="thumbnails`, `<use href="#icon-stremio" />`, `data-fold="stremio" open`,
		`href="https://web.stremio.com/#/detail/series/tt100/tt100:1:2"`, `href="/search?in=stremio&amp;q=A&#43;Show"`, `aria-label="Hide Read"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("no %q in %s", want, page)
		}
	}
	for _, not := range []string{"Connect Stremio", "For You", "hidden-", `class="more"`, "Sort Subscriptions", `title="Queue"><svg aria-hidden="true"><use href="#icon-queue" /></svg><span>`} {
		if strings.Contains(page, not) {
			t.Errorf("%q in %s", not, page)
		}
	}
	// Its own count is of what is unread from the last two days, as each source's is.
	if !strings.Contains(apptest.Sidebar.FindString(page), "Stremio</span> <small>2</small>") {
		t.Errorf("got %s", apptest.Sidebar.FindString(page))
	}
	if code := l.Code("/tv/lists"); code != http.StatusNotFound {
		t.Errorf("got %d", code)
	}
	// Thumbnails are in rows whatever their day, which each says itself. A list has them by day.
	film := time.Now().AddDate(2, 0, 0).UTC()
	for path, days := range map[string][]string{
		"/tv/new-episodes": {time.Now().Format("Monday, 2 January"), time.Now().AddDate(0, 0, -7).Format("Monday, 2 January")},
		"/tv/upcoming":     {film.Format("Monday, 2 January 2006")},
	} {
		if page := l.Page(path); strings.Contains(main(page), "<h2>") || strings.Count(page, `<div class="grid`) != 1 {
			t.Errorf("%s: got %s", path, page)
		}
		request := httptest.NewRequest(http.MethodGet, path, nil)
		request.AddCookie(&http.Cookie{Name: "view-stremio", Value: "list"})
		response := httptest.NewRecorder()
		l.Handler().ServeHTTP(response, request)
		for _, day := range days {
			if !strings.Contains(response.Body.String(), "<h2>"+day+"</h2>") {
				t.Errorf("%s: no %s in %s", path, day, response.Body)
			}
		}
	}
	if page := l.Page("/tv/upcoming"); !strings.Contains(page, ">"+film.Format("Mon, 2 Jan 2006")+"</time>") || strings.Contains(page, `action="/item/`) {
		t.Errorf("got %s", page)
	}

	l.Do(`UPDATE items SET read = 1 WHERE external_id IN ('episode:tt100:1:2', 'series:tt400')`)
	for path, want := range map[string][]string{
		"/tv/continue-watching?unread=1": {"A Film", "Midway"}, "/tv/films?unread=1": {"A Film", "A Coming Film"},
		"/tv/new-episodes?unread=1": {"S01E01 · Pilot", "S01E01 · Last Week"}, "/tv/shows?unread=1": {"A Series"},
	} {
		if got := pageTitles(l.Page(path)); !slices.Equal(got, want) {
			t.Errorf("%s: got %q, want %q", path, got, want)
		}
	}
}

func TestOnlyGroupsWithSomethingAreListed(t *testing.T) {
	l, c := apptest.WithStremio(t)
	c.Library = c.Library[1:2]
	l.Shows(false)
	if page := l.Page("/tv"); !strings.Contains(page, `href="/tv/shows"`) || strings.Contains(page, `href="/tv/films"`) || strings.Contains(page, `href="/tv/upcoming"`) || strings.Contains(page, `href="/tv/new-episodes"`) {
		t.Errorf("got %s", page)
	}
	// The one shown is there without any, and says why.
	for path, want := range map[string]string{
		"/tv/continue-watching": "Nothing in Progress", "/tv/films": "No Films Yet", "/tv/new-episodes": "No New Episodes", "/tv/upcoming": "Nothing Upcoming",
	} {
		if page := l.Page(path); !strings.Contains(page, "<h2>"+want+"</h2>") || !strings.Contains(apptest.Sidebar.FindString(page), `href="`+path+`"`) {
			t.Errorf("%s: got %s", path, page)
		}
	}
	l.Do(`UPDATE items SET read = 1`)
	if page := l.Page("/tv?unread=1"); !strings.Contains(page, "All Caught Up") {
		t.Errorf("got %s", page)
	}
	l.Do(`DELETE FROM items WHERE source = 'stremio'`)
	if page := l.Page("/tv"); !strings.Contains(page, "Nothing from Stremio Yet") {
		t.Errorf("got %s", page)
	}
}

// What is in two groups is on the page twice, but has its ID once. Rows are short, and lists shorter.
func TestTVRows(t *testing.T) {
	l, c := apptest.WithStremio(t)
	for n := range 20 {
		c.Library = append(c.Library, apptest.StremioTitle("series", fmt.Sprintf("tmdb:%d", n), "Another", n, integration.Object{"timeOffset": 1, "video_id": "x"}))
	}
	l.Shows(false)
	for view, want := range map[string]int{"cards": 5, "list": 5, "thumbnails": 12} {
		request := httptest.NewRequest(http.MethodGet, "/tv", nil)
		request.AddCookie(&http.Cookie{Name: "view-stremio", Value: view})
		response := httptest.NewRecorder()
		l.Handler().ServeHTTP(response, request)
		page := response.Body.String()
		checkMarkup(t, "/tv as "+view, page)
		_, row, _ := strings.Cut(page, `<h2><a href="/tv/shows">`)
		row, _, _ = strings.Cut(row, "<h2>")
		if got := strings.Count(row, "<article"); got != want || !strings.Contains(row, "<article data-id=") || strings.Contains(page, " strip") != (view == "thumbnails") {
			t.Errorf("%s: got %d in %s", view, got, row)
		}
	}
	if got := len(pageTitles(l.Page("/tv/shows"))); got != 22 {
		t.Errorf("got %d", got)
	}
}

// Nothing but its own group and Stremio's page has what isn't out yet.
func TestUpcomingIsNowhereElse(t *testing.T) {
	l, _ := withGroups(t)
	soon := time.Now().Add(30 * time.Hour)
	for _, path := range []string{
		"/tv/new-episodes", "/queue", "/queue/stremio", "/search?q=soon", "/search?q=s01e01&in=stremio", "/api/briefing", "/api/queue", "/api/search?q=soon", "/hn?day=" + soon.Format(time.DateOnly),
	} {
		if page := l.Page(path); strings.Contains(page, "S01E01 · Soon") {
			t.Errorf("%s has it", path)
		}
	}
	far := time.Now().AddDate(1, 0, 0)
	tallies, err := l.Store.Tallies(t.Context(), time.Now().AddDate(0, 0, -2), far, "")
	for _, tally := range tallies {
		if tally.Source == "stremio" && tally.Unread != 2 {
			t.Errorf("%d are unread", tally.Unread)
		}
	}
	unread, failed := l.Store.Unread(t.Context(), []string{"stremio"}, time.Now().AddDate(0, 0, -2), far)
	if err != nil || failed != nil || len(unread) != 2 {
		t.Errorf("got %+v, %v, %v", unread, err, failed)
	}
	if day, _, err := l.Store.Before(t.Context(), "stremio", "", "", false, far); err != nil || day.After(time.Now()) {
		t.Errorf("got %v, %v", day, err)
	}
	if unscored, err := l.Store.Unscored(t.Context(), time.Now().AddDate(0, 0, -2)); err != nil || slices.ContainsFunc(unscored, func(i store.Item) bool { return i.Source == "stremio" }) {
		t.Errorf("got %+v, %v", unscored, err)
	}
}

func TestTVNotConnected(t *testing.T) {
	l, c := apptest.WithStremio(t)
	l.Shows(false)
	l.Do(`DELETE FROM settings WHERE name = '` + apptest.StremioSetting + `'`)
	c.Asked = nil
	for path, title := range map[string]string{"/tv": "S01E02 · Second", "/queue/stremio": "A Film"} {
		page := l.Page(path)
		if !strings.Contains(page, `action="/stremio/connect"`) || !strings.Contains(page, "new episodes of your shows") || strings.Contains(page, "Connect YouTube") || !strings.Contains(page, title) {
			t.Errorf("%s: got %s", path, page)
		}
	}
	page := l.Page("/stremio/connect")
	for _, want := range []string{"<title>Connect Stremio · Today</title>", "Your password is sent only to Stremio", `method="post" action="/stremio/connect"`, `aria-current="page"><span><svg aria-hidden="true"><use href="#icon-stremio" />`} {
		if !strings.Contains(page, want) {
			t.Errorf("no %q in %s", want, page)
		}
	}
	if strings.Contains(page, "Connect Pocket Casts") || strings.Contains(l.Page("/podcasts/connect"), "Connect Stremio") {
		t.Error("one sign-in's page names the other")
	}
	if _, cards := serviceCards(l.Page("/settings")); !strings.Contains(cards["Stremio"], ">Not Connected<") || !strings.Contains(cards["Stremio"], `action="/stremio/connect"`) {
		t.Errorf("got %s", cards["Stremio"])
	}
	l.Do(`DELETE FROM items WHERE source = 'stremio'`)
	for path, want := range map[string]string{"/tv": "Connect Stremio to see what you are watching, new episodes", "/queue/stremio": "Connect Stremio to see what you are watching"} {
		if page := l.Page(path); !strings.Contains(page, want) {
			t.Errorf("%s: got %s", path, page)
		}
	}
	if len(c.Asked) != 0 {
		t.Errorf("asked for %q", c.Asked)
	}
}

// What is in Stremio isn't ranked, so liking it would do nothing.
func TestStremioHasNoVotes(t *testing.T) {
	l, _ := apptest.WithStremio(t)
	l.Shows(false)
	for _, view := range []string{"cards", "list", "thumbnails"} {
		for _, path := range []string{"/tv", "/queue/stremio"} {
			request := httptest.NewRequest(http.MethodGet, path, nil)
			request.AddCookie(&http.Cookie{Name: "view-stremio", Value: view})
			response := httptest.NewRecorder()
			l.Handler().ServeHTTP(response, request)
			page := response.Body.String()
			checkMarkup(t, path, page)
			if !strings.Contains(page, "<article") || strings.Contains(page, `class="votes"`) {
				t.Errorf("%s as %s: got %s", path, view, page)
			}
		}
		if !strings.Contains(inView(l, "/youtube", view), `class="votes"`) {
			t.Errorf("videos have no votes as %s", view)
		}
	}
}

func TestQueueHasTheWatchlist(t *testing.T) {
	l, _ := apptest.WithStremio(t)
	l.Shows(false)
	l.Watch("2", "later")
	for path, want := range map[string][]string{
		"/queue/stremio":            {"A Film", "A Series"},
		"/queue/stremio?sort=old":   {"A Series", "A Film"},
		"/queue/stremio?sort=title": {"A Film", "A Series"},
		"/queue/youtube":            {"A video"},
	} {
		if got := pageTitles(l.Page(path)); !slices.Equal(got, want) {
			t.Errorf("%s: got %q, want %q", path, got, want)
		}
	}
	if got := pageTitles(l.Page("/queue")); len(got) != 3 || got[2] != "A Series" {
		t.Errorf("got %q", got)
	}
	page := l.Page("/queue/stremio")
	for _, want := range []string{"<title>Stremio Queue · Today</title>", `href="https://web.stremio.com/#/detail/series/tt200"`, `href="https://web.stremio.com/#/detail/movie/tt300"`} {
		if !strings.Contains(page, want) {
			t.Errorf("no %q in %s", want, page)
		}
	}
	var services []string
	for _, link := range sideLink.FindAllStringSubmatch(apptest.Sidebar.FindString(page), -1) {
		if strings.Count(link[1], "/") < 3 && !strings.HasPrefix(link[1], "/playlist") && !slices.Contains([]string{"/queue/in-progress", "/queue/playlist", "/queue/unplayed"}, link[1]) {
			services = append(services, link[3]+" "+link[4])
		}
	}
	if want := []string{"All 3", "Pocket Casts 0", "Stremio 2", "YouTube 1"}; !slices.Equal(services, want) {
		t.Errorf("got %q, want %q", services, want)
	}
	l.Do(`UPDATE stremio SET queued = 0`)
	if page := l.Page("/queue/stremio"); !strings.Contains(page, "Shows and films you are watching in Stremio") {
		t.Errorf("got %s", page)
	}
}

func TestAPIHasStremio(t *testing.T) {
	l, c := apptest.WithStremio(t)
	l.Shows(false)
	c.Asked = nil
	for path, want := range map[string][]string{
		"/api/queue?service=stremio":          {"A Film", "A Series"},
		"/api/search?q=a+show+s01&in=stremio": {"S01E02 · Second", "S01E01 · Pilot"},
		"/api/search?q=film&in=stremio":       {"A Film"},
		"/api/search?q=stremio":               {},
	} {
		expectTitles(t, path, ask(t, l, http.MethodGet, path, http.StatusOK).Items, want...)
	}
	expectTitles(t, "get_queue", found(t, l, "get_queue", `{"service":"stremio"}`).Items, "A Film", "A Series")
	expectTitles(t, "search", found(t, l, "search", `{"query":"pilot","in":"stremio"}`).Items, "S01E01 · Pilot")
	if got := use(t, l, "get_queue", `{"service":"karakeep"}`, true); got != "service must be youtube, podcast or stremio" {
		t.Errorf("said %q", got)
	}
	if listed := send(t, l, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, http.StatusOK); !strings.Contains(string(listed.Result), `"enum":["youtube","podcast","stremio"]`) || !strings.Contains(string(listed.Result), "podcast, stremio, book") {
		t.Errorf("got %s", listed.Result)
	}
	var counts struct {
		Unread struct {
			BySource map[string]int `json:"by_source"`
		}
		Queue map[string]int
	}
	overview := ask(t, l, http.MethodGet, "/api/briefing", http.StatusOK)
	if err := json.Unmarshal(overview.Counts, &counts); err != nil || counts.Unread.BySource["stremio"] != 2 || counts.Queue["stremio"] != 2 || counts.Queue["total"] != 2 {
		t.Errorf("got %s, %v", overview.Counts, err)
	}
	if top := apiTitles(overview.Top); !slices.Contains(top, "S01E01 · Pilot") || slices.Contains(top, "A Film") {
		t.Errorf("got %q", top)
	}
	if len(c.Asked) != 0 {
		t.Errorf("asked for %q", c.Asked)
	}
}

func TestStremioSecretIsNeverShown(t *testing.T) {
	l, c := apptest.WithStremio(t)
	l.Shows(false)
	c.Say("/api/datastoreGet", apptest.StremioKey+apptest.StremioPassword, http.StatusBadGateway)
	l.App.Stremio.Note(time.Hour, l.App.Stremio.Sync(t.Context()))
	_, cards := serviceCards(l.Page("/settings"))
	for _, want := range []string{">Not Updating<", "answered 502 Bad Gateway", "Sync Now", "Disconnect Stremio?"} {
		if !strings.Contains(cards["Stremio"], want) {
			t.Errorf("no %q in %s", want, cards["Stremio"])
		}
	}
	for _, form := range []url.Values{{"email": {apptest.StremioEmail}, "password": {"hidden-wrong"}}, {"authKey": {"hidden-wrong"}}} {
		if code, to, body := postTo(l, "/stremio/connect", form); code != http.StatusSeeOther || to != "/stremio/connect" || strings.Contains(body, "hidden-") {
			t.Errorf("got %d to %q", code, to)
		}
		for _, path := range []string{"/settings", "/tv", "/stremio/connect", "/queue", "/queue/stremio", "/search?q=a", "/api/briefing", "/api/queue", "/api/search?q=a"} {
			if strings.Contains(l.Page(path), "hidden-") {
				t.Errorf("%s has a secret", path)
			}
		}
	}
	for _, name := range []string{"get_briefing", "get_queue"} {
		if strings.Contains(use(t, l, name, `{}`, false), "hidden-") {
			t.Errorf("%s has a secret", name)
		}
	}
	for _, action := range []string{"sync", "disconnect"} {
		if code, to, _ := postTo(l, "/settings/"+action, url.Values{"id": {"stremio"}}); code != http.StatusSeeOther || to != fmt.Sprintf("/settings?%s=stremio", map[string]string{"sync": "synced", "disconnect": "disconnected"}[action]) {
			t.Errorf("%s: got %d to %q", action, code, to)
		}
	}
	if page := l.Page("/tv"); !strings.Contains(page, "S01E01 · Pilot") || !strings.Contains(page, "Connect Stremio") {
		t.Errorf("got %s", page)
	}
}

func TestStremioPictures(t *testing.T) {
	l, _ := apptest.WithStremio(t)
	l.Shows(false)
	for path, want := range map[string]string{
		"/tv":            `<img class="artwork" src="https://episodes.metahub.space/tt100/1/2/w780.jpg"`,
		"/queue/stremio": `<img class="artwork" src="https://images.metahub.space/poster/small/tt300/img"`,
	} {
		page := l.Page(path)
		if !strings.Contains(page, want) || strings.Contains(page, `class="grid covers"`) != (path == "/queue/stremio") {
			t.Errorf("%s: got %s", path, page)
		}
	}
	response := httptest.NewRecorder()
	l.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/tv", nil))
	_, pictures, _ := strings.Cut(response.Header().Get("Content-Security-Policy"), "img-src ")
	pictures, _, _ = strings.Cut(pictures, ";")
	for _, host := range []string{"https://episodes.metahub.space", "https://image.tmdb.org", "https://images.metahub.space"} {
		if !slices.Contains(strings.Fields(pictures), host) {
			t.Errorf("%s isn't in %q", host, pictures)
		}
	}
}

// Its own address stays the same as the reader goes on, so that a bookmark of it does too.
func TestAShowOpensWhereItGoesOn(t *testing.T) {
	l, c := apptest.WithStremio(t)
	for _, next := range []string{"tt200:1:4", "tt200:1:5"} {
		c.Library[1] = apptest.StremioTitle("series", "tt200", "A Series", 3, integration.Object{"timeOffset": 1, "duration": 9, "video_id": next})
		l.Shows(false)
		if page := l.Page("/queue/stremio"); !strings.Contains(page, `href="https://web.stremio.com/#/detail/series/tt200/`+next+`"`) {
			t.Errorf("no %s in %s", next, page)
		}
		if n := l.Count(`SELECT COUNT(*) FROM items WHERE url = 'https://web.stremio.com/#/detail/series/tt200'`); n != 1 {
			t.Errorf("%d have its address", n)
		}
	}
}

// What Trakt brought before Stremio took its place stays, as Stremio's.
func TestWhatTraktBroughtStays(t *testing.T) {
	l, _ := apptest.WithStremio(t)
	l.Shows(false)
	l.Do(`INSERT INTO items (source, external_id, title, url, discussion_url, section, points, comments, picture, at) VALUES
		('trakt', 'show:7', 'A Series (2026)', 'https://web.stremio.com/#/detail/series/tt200', '', 'Show', 0, 0, '', 1),
		('trakt', 'show:8', 'Old Series', 'https://web.stremio.com/#/detail/series/tt800', '', 'Show', 0, 0, '', 1)`)
	expectTitles(t, "search", ask(t, l, http.MethodGet, "/api/search?q=series&in=stremio", http.StatusOK).Items, "A Series", "Old Series")
	page := l.Page("/search?q=old+series")
	if !strings.Contains(page, "#icon-stremio") || strings.Contains(page, "icon-trakt") || strings.Contains(page, "in=trakt") {
		t.Errorf("got %s", page)
	}
}
