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
)

func TestTVPage(t *testing.T) {
	l, _ := apptest.WithStremio(t)
	l.Shows(false)
	page := l.Page("/tv")
	// What is only in the library came out on no day, even if it was added today.
	if got := pageTitles(page); !slices.Equal(got, []string{"S01E02 · Second", "S01E01 · Pilot"}) {
		t.Errorf("got %q", got)
	}
	for _, want := range []string{
		"<title>Stremio · Today</title>", `<body class="thumbnails`, "<h2>" + time.Now().Format("Monday, 2 January") + "</h2>", `<use href="#icon-stremio" />`,
		`href="https://web.stremio.com/#/detail/series/tt100/tt100:1:2"`, `href="/search?in=stremio&amp;q=A&#43;Show"`, `aria-label="Hide Read"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("no %q in %s", want, page)
		}
	}
	for _, not := range []string{"Connect Stremio", "For You", "hidden-", `class="more"`, `title="Queue"><svg aria-hidden="true"><use href="#icon-queue" /></svg><span>`} {
		if strings.Contains(page, not) {
			t.Errorf("%q in %s", not, page)
		}
	}
	if !strings.Contains(apptest.Sidebar.FindString(page), "Stremio</span> <small>2</small>") {
		t.Errorf("got %s", apptest.Sidebar.FindString(page))
	}
	l.Do(`UPDATE items SET read = 1 WHERE external_id = 'episode:tt100:1:2'`)
	if got := pageTitles(l.Page("/tv?unread=1")); !slices.Equal(got, []string{"S01E01 · Pilot"}) {
		t.Errorf("got %q", got)
	}

	// More skips the days without anything.
	l.Do(`UPDATE items SET at = ? WHERE external_id = 'episode:tt100:1:1'`, time.Now().AddDate(0, 0, -9).Unix())
	older := "/tv?day=" + time.Now().AddDate(0, 0, -9).Format(time.DateOnly)
	if page := l.Page("/tv"); !strings.Contains(page, `class="more" href="`+older+`"`) {
		t.Errorf("no %s in %s", older, page)
	}
	if got := pageTitles(l.Page(older)); !slices.Equal(got, []string{"S01E01 · Pilot"}) {
		t.Errorf("got %q", got)
	}
	l.Do(`DELETE FROM items WHERE source = 'stremio'`)
	if page := l.Page("/tv"); !strings.Contains(page, "No New Episodes") {
		t.Errorf("got %s", page)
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
	for path, want := range map[string]string{"/tv": "Connect Stremio to add new episodes", "/queue/stremio": "Connect Stremio to see what you are watching"} {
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
