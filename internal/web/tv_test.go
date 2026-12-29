package web_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/apptest"
)

func TestTVPage(t *testing.T) {
	l, _ := apptest.WithTrakt(t)
	l.Shows(false)
	page := l.Page("/tv")
	// What is only on the watchlist came out on no day, even if it was added today.
	if got := pageTitles(page); !slices.Equal(got, []string{"S01E02 · Second", "S01E01 · Pilot"}) {
		t.Errorf("got %q", got)
	}
	for _, want := range []string{
		"<title>TV &amp; Film · Today</title>", `<body class="thumbnails`, "<h2>" + time.Now().Format("Monday, 2 January") + "</h2>", `<use href="#icon-trakt" />`,
		`href="https://web.stremio.com/#/detail/series/tt100/tt100:1:2"`, `href="/search?in=trakt&amp;q=A&#43;Show"`, `aria-label="Hide Read"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("no %q in %s", want, page)
		}
	}
	for _, not := range []string{"Connect Trakt", "For You", "hidden-", `class="more"`, `title="Queue"><svg aria-hidden="true"><use href="#icon-queue" /></svg><span>`} {
		if strings.Contains(page, not) {
			t.Errorf("%q in %s", not, page)
		}
	}
	if !strings.Contains(apptest.Sidebar.FindString(page), "TV &amp; Film</span> <small>2</small>") {
		t.Errorf("got %s", apptest.Sidebar.FindString(page))
	}
	l.Do(`UPDATE items SET read = 1 WHERE external_id = 'ep:2'`)
	if got := pageTitles(l.Page("/tv?unread=1")); !slices.Equal(got, []string{"S01E01 · Pilot"}) {
		t.Errorf("got %q", got)
	}

	// More skips the days without anything.
	l.Do(`UPDATE items SET at = ? WHERE external_id = 'ep:1'`, time.Now().AddDate(0, 0, -9).Unix())
	older := "/tv?day=" + time.Now().AddDate(0, 0, -9).Format(time.DateOnly)
	if page := l.Page("/tv"); !strings.Contains(page, `class="more" href="`+older+`"`) {
		t.Errorf("no %s in %s", older, page)
	}
	if got := pageTitles(l.Page(older)); !slices.Equal(got, []string{"S01E01 · Pilot"}) {
		t.Errorf("got %q", got)
	}
	l.Do(`DELETE FROM items WHERE source = 'trakt'`)
	if page := l.Page("/tv"); !strings.Contains(page, "No New Episodes") {
		t.Errorf("got %s", page)
	}
}

func TestTVNotConnected(t *testing.T) {
	l, c := apptest.WithTrakt(t)
	l.Shows(false)
	l.Do(`DELETE FROM settings WHERE name = '` + apptest.TraktToken + `'`)
	c.Asked = nil
	for path, title := range map[string]string{"/tv": "S01E02 · Second", "/queue/trakt": "A Film (2026)"} {
		page := l.Page(path)
		if !strings.Contains(page, `action="/trakt/connect"`) || !strings.Contains(page, "your Trakt watchlist") || strings.Contains(page, "Connect YouTube") || !strings.Contains(page, title) {
			t.Errorf("%s: got %s", path, page)
		}
	}
	page := l.Page("/trakt/connect")
	for _, want := range []string{"<title>Connect Trakt · Today</title>", "approve in Trakt, so Today never sees your password", `method="post" action="/trakt/connect"`, `aria-current="page"><span><svg aria-hidden="true"><use href="#icon-trakt" />`} {
		if !strings.Contains(page, want) {
			t.Errorf("no %q in %s", want, page)
		}
	}
	if strings.Contains(page, "Pocket Casts") || strings.Contains(l.Page("/podcasts/connect"), "Trakt") {
		t.Error("one sign-in's page names the other")
	}
	if _, cards := serviceCards(l.Page("/settings")); !strings.Contains(cards["Trakt"], ">Not Connected<") || !strings.Contains(cards["Trakt"], `action="/trakt/connect"`) {
		t.Errorf("got %s", cards["Trakt"])
	}
	l.Do(`DELETE FROM items WHERE source = 'trakt'`)
	for path, want := range map[string]string{"/tv": "Connect Trakt to add new episodes", "/queue/trakt": "Connect Trakt to see your watchlist"} {
		if page := l.Page(path); !strings.Contains(page, want) {
			t.Errorf("%s: got %s", path, page)
		}
	}
	if len(c.Asked) != 0 {
		t.Errorf("asked for %q", c.Asked)
	}
}

func TestQueueHasTheWatchlist(t *testing.T) {
	l, _ := apptest.WithTrakt(t)
	l.Shows(false)
	l.Watch("2", "later")
	for path, want := range map[string][]string{
		"/queue/trakt":            {"A Film (2026)", "A Series (2026)"},
		"/queue/trakt?sort=old":   {"A Series (2026)", "A Film (2026)"},
		"/queue/trakt?sort=title": {"A Film (2026)", "A Series (2026)"},
		"/queue/youtube":          {"A video"},
	} {
		if got := pageTitles(l.Page(path)); !slices.Equal(got, want) {
			t.Errorf("%s: got %q, want %q", path, got, want)
		}
	}
	if got := pageTitles(l.Page("/queue")); len(got) != 3 || got[2] != "A Series (2026)" {
		t.Errorf("got %q", got)
	}
	page := l.Page("/queue/trakt")
	for _, want := range []string{"<title>Trakt Queue · Today</title>", `href="https://web.stremio.com/#/detail/series/tt200"`, `href="https://web.stremio.com/#/detail/movie/tt300"`} {
		if !strings.Contains(page, want) {
			t.Errorf("no %q in %s", want, page)
		}
	}
	var services []string
	for _, link := range sideLink.FindAllStringSubmatch(apptest.Sidebar.FindString(page), -1) {
		if strings.Count(link[1], "/") < 3 && !strings.HasPrefix(link[1], "/playlist") && !slices.Contains([]string{"/queue/in-progress", "/queue/playlist", "/queue/unplayed", "/queue/up-next"}, link[1]) {
			services = append(services, link[3]+" "+link[4])
		}
	}
	if want := []string{"Everything 3", "Pocket Casts 0", "Trakt 2", "YouTube 1"}; !slices.Equal(services, want) {
		t.Errorf("got %q, want %q", services, want)
	}
	l.Do(`UPDATE trakt SET watchlist = 0`)
	if page := l.Page("/queue/trakt"); !strings.Contains(page, "Shows and films on your Trakt watchlist show here.") {
		t.Errorf("got %s", page)
	}
}

func TestTVNeedsTrakt(t *testing.T) {
	l := apptest.WithLists(t)
	for _, path := range []string{"/tv", "/queue/trakt", "/trakt/connect"} {
		if code := l.Code(path); code != http.StatusNotFound {
			t.Errorf("%s: got %d", path, code)
		}
	}
	if code := l.Post("/trakt/connect", nil); code == http.StatusSeeOther {
		t.Errorf("connecting got %d", code)
	}
	for _, path := range []string{"/youtube", "/queue", "/podcasts/connect"} {
		if page := l.Page(path); strings.Contains(page, `href="/tv"`) || strings.Contains(page, "Trakt") {
			t.Errorf("%s mentions Trakt", path)
		}
	}
	for _, path := range []string{"/api/briefing", "/api/queue"} {
		if answer := l.Page(path); strings.Contains(answer, "trakt") {
			t.Errorf("%s: got %s", path, answer)
		}
	}
	ask(t, l, http.MethodGet, "/api/queue?service=trakt", http.StatusBadRequest)
	if listed := send(t, l, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, http.StatusOK); strings.Contains(strings.ToLower(string(listed.Result)), "trakt") {
		t.Errorf("got %s", listed.Result)
	}
}

func TestAPIHasTrakt(t *testing.T) {
	l, c := apptest.WithTrakt(t)
	l.Shows(false)
	c.Asked = nil
	for path, want := range map[string][]string{
		"/api/queue?service=trakt":          {"A Film (2026)", "A Series (2026)"},
		"/api/search?q=a+show+s01&in=trakt": {"S01E02 · Second", "S01E01 · Pilot"},
		"/api/search?q=film&in=trakt":       {"A Film (2026)"},
		"/api/search?q=stremio":             {},
	} {
		expectTitles(t, path, ask(t, l, http.MethodGet, path, http.StatusOK).Items, want...)
	}
	expectTitles(t, "get_queue", found(t, l, "get_queue", `{"service":"trakt"}`).Items, "A Film (2026)", "A Series (2026)")
	expectTitles(t, "search", found(t, l, "search", `{"query":"pilot","in":"trakt"}`).Items, "S01E01 · Pilot")
	if got := use(t, l, "get_queue", `{"service":"karakeep"}`, true); got != "service must be youtube, podcast or trakt" {
		t.Errorf("said %q", got)
	}
	if listed := send(t, l, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, http.StatusOK); !strings.Contains(string(listed.Result), `"enum":["youtube","podcast","trakt"]`) || !strings.Contains(string(listed.Result), "podcast, trakt, book") {
		t.Errorf("got %s", listed.Result)
	}
	var counts struct {
		Unread struct {
			BySource map[string]int `json:"by_source"`
		}
		Queue map[string]int
	}
	overview := ask(t, l, http.MethodGet, "/api/briefing", http.StatusOK)
	if err := json.Unmarshal(overview.Counts, &counts); err != nil || counts.Unread.BySource["trakt"] != 2 || counts.Queue["trakt"] != 2 || counts.Queue["total"] != 2 {
		t.Errorf("got %s, %v", overview.Counts, err)
	}
	if top := apiTitles(overview.Top); !slices.Contains(top, "S01E01 · Pilot") || slices.Contains(top, "A Film (2026)") {
		t.Errorf("got %q", top)
	}
	if len(c.Asked) != 0 {
		t.Errorf("asked for %q", c.Asked)
	}
}

func TestTraktSettingsAndSecrets(t *testing.T) {
	l, c := apptest.WithTrakt(t)
	l.Shows(false)
	c.Say("/sync/watchlist/movies", "hidden-access-0 "+apptest.TraktSecret, http.StatusBadGateway)
	l.App.Trakt.Note(time.Hour, l.App.Trakt.Sync(t.Context()))
	_, cards := serviceCards(l.Page("/settings"))
	for _, want := range []string{">Connected<", "answered 502 Bad Gateway", "Sync Now", "Disconnect Trakt?"} {
		if !strings.Contains(cards["Trakt"], want) {
			t.Errorf("no %q in %s", want, cards["Trakt"])
		}
	}
	for _, path := range []string{"/settings", "/tv", "/trakt/connect", "/queue", "/queue/trakt", "/search?q=a", "/api/briefing", "/api/queue", "/api/search?q=a"} {
		if strings.Contains(l.Page(path), "hidden-") {
			t.Errorf("%s has a secret", path)
		}
	}
	for _, name := range []string{"get_briefing", "get_queue"} {
		if strings.Contains(use(t, l, name, `{}`, false), "hidden-") {
			t.Errorf("%s has a secret", name)
		}
	}
	for _, action := range []string{"sync", "disconnect"} {
		if code, to, _ := postTo(l, "/settings/"+action, url.Values{"id": {"trakt"}}); code != http.StatusSeeOther || to != fmt.Sprintf("/settings?%s=trakt", map[string]string{"sync": "synced", "disconnect": "disconnected"}[action]) {
			t.Errorf("%s: got %d to %q", action, code, to)
		}
	}
	if page := l.Page("/tv"); !strings.Contains(page, "S01E01 · Pilot") || !strings.Contains(page, "Connect Trakt") {
		t.Errorf("got %s", page)
	}
}
