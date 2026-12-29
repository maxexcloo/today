package web_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/config"
	"github.com/maxexcloo/today/internal/store"
)

var serviceCard = regexp.MustCompile(`(?s)<details class="card service" data-service="[a-z]+" (?:open)?>.*?<h3><svg aria-hidden="true"><use href="#icon-[a-z]+" /></svg>([^<]*)</h3>.*?</details>`)

// serviceCards are the integrations on Settings by name, and their names in order.
func serviceCards(page string) (names []string, cards map[string]string) {
	cards = map[string]string{}
	for _, found := range serviceCard.FindAllStringSubmatch(page, -1) {
		names = append(names, found[1])
		cards[found[1]] = found[0]
	}
	return names, cards
}

// postTo sends a form, and gives the status and where it leads.
func postTo(l *apptest.Test, path string, form url.Values, headers ...string) (int, string, string) {
	request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for n := 0; n < len(headers); n += 2 {
		request.Header.Set(headers[n], headers[n+1])
	}
	response := httptest.NewRecorder()
	l.Handler().ServeHTTP(response, request)
	return response.Code, response.Header().Get("Location"), response.Body.String()
}

func TestSettingsListsEveryIntegration(t *testing.T) {
	bare, whole := apptest.New(t), apptest.WithPodcasts(t)
	whole.App.PocketCasts.Note(10*time.Minute, errors.New("a made-up failure"))
	names, cards := serviceCards(bare.Page("/settings"))
	if want := []string{"AI", "BookOrbit", "Hacker News", "Home Assistant", "Karakeep", "Miniflux", "Pocket Casts", "Reddit", "Stremio", "YouTube"}; !slices.Equal(names, want) {
		t.Errorf("got %q", names)
	}
	_, connected := serviceCards(whole.Page("/settings"))
	for _, test := range []struct {
		card       string
		has, lacks []string
	}{
		{cards["AI"], []string{">Not Configured<", "<code>OPENAI_BASE_URL</code>"}, []string{"<button", "Synced"}},
		{cards["BookOrbit"], []string{">Not Configured<", "<code>BOOKORBIT_URL</code>, <code>BOOKORBIT_PUBLIC_URL</code>, <code>BOOKORBIT_API_KEY</code>"}, []string{"<button", "Synced"}},
		{cards["Stremio"], []string{">Not Connected<", "#icon-stremio", `action="/stremio/connect"`, "Connect Stremio"}, []string{"Sync Now", "Disconnect"}},
		{cards["YouTube"], []string{">Not Configured<", "<code>GOOGLE_CLIENT_ID</code>"}, []string{"<button"}},
		{cards["Hacker News"], []string{">Active<", "#icon-hn", "Not Yet Synced", "Sync Now"}, []string{"Disconnect", "Next Sync"}},
		{cards["Pocket Casts"], []string{">Not Connected<", `action="/podcasts/connect"`, "Connect Pocket Casts"}, []string{"Sync Now", "Disconnect"}},
		{connected["Karakeep"], []string{">Connected<", "Sync Now"}, []string{"Disconnect", "KARAKEEP"}},
		{connected["Pocket Casts"], []string{`<span class="badge error">Not Updating<`, "Not Updating: a made-up failure", "Next Sync at", "Disconnect Pocket Casts?"}, []string{"/podcasts/connect", ">Connected<"}},
		{connected["YouTube"], []string{`<span class="badge active">Connected<`, "Disconnect YouTube?"}, []string{"/youtube/connect"}},
	} {
		for _, want := range test.has {
			if !strings.Contains(test.card, want) {
				t.Errorf("no %q in %s", want, test.card)
			}
		}
		for _, not := range test.lacks {
			if strings.Contains(test.card, not) {
				t.Errorf("%q is in %s", not, test.card)
			}
		}
	}
	response := httptest.NewRecorder()
	bare.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/settings", nil))
	if response.Code != http.StatusOK || response.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("got %d with %v", response.Code, response.Header())
	}
	if !strings.Contains(bare.Page("/"), `href="/settings"`) {
		t.Error("nothing leads to Settings")
	}
}

func TestSettingsShowsNoSecrets(t *testing.T) {
	l := apptest.WithLists(t)
	l.Config.Google = config.Google{ID: "hidden-id", Secret: "hidden-secret"}
	l.Config.Karakeep.Key, l.Config.KarakeepTabs, l.Config.Miniflux = "hidden-karakeep", config.Service{URL: "http://127.0.0.1:1", Key: "hidden-tabs"}, config.Service{URL: "http://127.0.0.1:1", Key: "hidden-miniflux"}
	l.SetModel("http://127.0.0.1:1")
	l.Config.OpenAI.Key = "hidden-ai"
	l.Build()
	for name, value := range map[string]string{"youtube-token": `{"access_token":"hidden-access","refresh_token":"hidden-refresh"}`, apptest.PodcastToken: "hidden-podcast"} {
		if err := l.Store.SetSetting(t.Context(), name, value); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{"/settings", "/settings?saved=1", "/settings?synced=youtube"} {
		if page := l.Page(path); !strings.Contains(page, "Disconnect YouTube?") || strings.Contains(page, "hidden-") {
			t.Errorf("%s has a secret, or isn't whole", path)
		}
	}
	// What the address says is never shown back.
	if page := l.Page("/settings?synced=other-text&disconnected=other-text&saved=other-text"); strings.Contains(page, `class="notice"`) {
		t.Error("an unknown service has a notice")
	}
}

func TestSettingsSync(t *testing.T) {
	l := apptest.WithLists(t)
	l.App.Karakeep.Everything()
	for _, test := range []struct {
		id, to, notice string
		code           int
		karakeep       bool
	}{
		{"youtube", "/settings?synced=youtube", "Syncing YouTube Now", http.StatusSeeOther, false},
		{"karakeep", "/settings?synced=karakeep", "Syncing Karakeep Now", http.StatusSeeOther, true},
		{"", "/settings?synced=all", "Syncing Everything Now", http.StatusSeeOther, true},
		{"podcast", "", "", http.StatusNotFound, false}, // Not connected.
		{"ai", "", "", http.StatusNotFound, false},      // Not set up.
		{"other", "", "", http.StatusNotFound, false},
	} {
		code, to, _ := postTo(l, "/settings/sync", url.Values{"id": {test.id}})
		if code != test.code || to != test.to || l.App.Karakeep.Everything() != test.karakeep {
			t.Errorf("%q: got %d to %q", test.id, code, to)
		}
		if test.to != "" && !strings.Contains(l.Page(to), test.notice) {
			t.Errorf("%q: no notice", test.id)
		}
	}
}

func TestSettingsDisconnect(t *testing.T) {
	l := apptest.WithPodcasts(t)
	for _, id := range []string{"", "karakeep", "other"} {
		if code, _, _ := postTo(l.Test, "/settings/disconnect", url.Values{"id": {id}}); code != http.StatusNotFound {
			t.Errorf("%q: got %d", id, code)
		}
	}
	for _, action := range []string{"disconnect", "preferences", "sync"} {
		if code, _, _ := postTo(l.Test, "/settings/"+action, url.Values{"id": {"podcast"}}, "Sec-Fetch-Site", "cross-site"); code != http.StatusForbidden {
			t.Errorf("another site's %s got %d", action, code)
		}
	}
	if l.Token() == "" {
		t.Fatal("another site disconnected it")
	}
	for range 2 { // Pressing it twice does no harm.
		if code, to, _ := postTo(l.Test, "/settings/disconnect", url.Values{"id": {"podcast"}}); code != http.StatusSeeOther || to != "/settings?disconnected=podcast" || l.Token() != "" {
			t.Errorf("got %d to %q", code, to)
		}
	}
	page := l.Page("/settings?disconnected=podcast")
	if _, cards := serviceCards(page); !strings.Contains(page, "Pocket Casts Disconnected") || !strings.Contains(cards["Pocket Casts"], "/podcasts/connect") || !strings.Contains(cards["YouTube"], ">Connected<") {
		t.Errorf("got %s", page)
	}
}

func TestSettingsPreferences(t *testing.T) {
	l := apptest.New(t)
	form := func(hours string) url.Values {
		return url.Values{"id": {"ai"}, "briefing": {"1"}, "hours": {hours}}
	}
	general := func(apart string) url.Values { return url.Values{"follows": {"title"}, "apart": {apart}} }
	expect := func(want store.Preferences) {
		t.Helper()
		if got, err := l.Store.Preferences(t.Context()); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("got %+v, %v, want %+v", got, err, want)
		}
	}
	// Without a model its preferences have no form, and stay as they were.
	if page := l.Page("/settings"); strings.Contains(page, `name="ranking"`) || strings.Contains(page, `name="hours"`) || !strings.Contains(page, `name="apart"`) {
		t.Error("a model's preferences are offered without one")
	}
	if code, to, _ := postTo(l, "/settings/preferences", general("Music\r\nRock, Slow\r\n")); code != http.StatusSeeOther || to != "/settings?saved=1" {
		t.Errorf("got %d to %q", code, to)
	}
	if code, _, _ := postTo(l, "/settings/preferences", form("1")); code != http.StatusNotFound {
		t.Errorf("got %d", code)
	}
	expect(store.Preferences{Ranking: true, Briefing: true, BriefingHours: []int{5, 11, 17}, FollowsOrder: "title", KeptApart: []string{"Music", "Rock, Slow"}})

	l.SetModel("http://127.0.0.1:1")
	if code, to, _ := postTo(l, "/settings/preferences", form("20, 6 6")); code != http.StatusSeeOther || to != "/settings?saved=ai" {
		t.Errorf("got %d to %q", code, to)
	}
	saved := store.Preferences{Briefing: true, BriefingHours: []int{6, 20}, FollowsOrder: "title", KeptApart: []string{"Music", "Rock, Slow"}}
	expect(saved)
	page := l.Page("/settings?saved=ai")
	for _, want := range []string{"AI Preferences Saved", `value="6, 20"`, `name="briefing" value="1" checked`, `name="ranking" value="1"  />`, `value="title" selected`, "Music\nRock, Slow</textarea>"} {
		if !strings.Contains(page, want) {
			t.Errorf("no %s in %s", want, page)
		}
	}

	for _, hours := range []string{"", "24", "-1", "5am", "5, <b>"} {
		code, _, page := postTo(l, "/settings/preferences", form(hours))
		if code != http.StatusBadRequest || !strings.Contains(page, "Choose briefing hours from 0 to 23") || strings.Contains(page, ", <b>") {
			t.Errorf("%q: got %d", hours, code)
		}
	}
	if code, _, _ := postTo(l, "/settings/preferences", url.Values{"follows": {"other"}}); code != http.StatusBadRequest {
		t.Errorf("got %d", code)
	}
	expect(saved)

	if code, _, _ := postTo(l, "/settings/preferences", general(" \r\n")); code != http.StatusSeeOther {
		t.Errorf("got %d", code)
	}
	saved.KeptApart = []string{}
	expect(saved)

	// The View menu still works beside a form that was refused.
	response := httptest.NewRecorder()
	l.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/settings/preferences?theme=dark", nil))
	if to := response.Header().Get("Location"); response.Code != http.StatusSeeOther || to != "/settings?theme=dark" {
		t.Errorf("got %d to %q", response.Code, to)
	}
}

// Each service is folded unless it needs attention, was just changed or its form was refused, and has its own form.
func TestSettingsFolds(t *testing.T) {
	l, _ := apptest.WithHome(t)
	l.SetModel("http://127.0.0.1:1")
	open := func(page string) string {
		t.Helper()
		var open []string
		names, cards := serviceCards(page)
		for _, name := range names {
			head, _, _ := strings.Cut(cards[name], ">")
			if strings.HasSuffix(head, " open") {
				open = append(open, name)
			}
			_, body, _ := strings.Cut(cards[name], "</summary>")
			for owner, field := range map[string]string{"AI": `name="hours"`, "Home Assistant": `name="weather"`} {
				if strings.Contains(body, field) != (name == owner) {
					t.Errorf("%s has %s: %t", name, field, name != owner)
				}
			}
			if strings.Contains(body, `name="follows"`) || strings.Contains(body, `name="apart"`) {
				t.Errorf("%s has what is about no one service", name)
			}
		}
		if len(names) != 10 {
			t.Errorf("got %q", names)
		}
		return strings.Join(open, ", ")
	}
	for path, want := range map[string]string{"/settings": "", "/settings?saved=1": "", "/settings?saved=ai": "AI", "/settings?synced=all": "", "/settings?synced=hn": "Hacker News", "/settings?disconnected=youtube": "YouTube"} {
		if got := open(l.Page(path)); got != want {
			t.Errorf("%s opens %q, want %q", path, got, want)
		}
	}
	for id, want := range map[string]string{"ai": "AI", "homeassistant": "Home Assistant"} {
		if _, _, page := postTo(l, "/settings/preferences", url.Values{"id": {id}, "hours": {"24"}, "weather": {"wrong"}}); open(page) != want {
			t.Errorf("refusing %s's form opens %q", id, open(page))
		}
	}
	l.App.HackerNews.Note(time.Hour, errors.New("a made-up failure"))
	if got := open(l.Page("/settings")); got != "Hacker News" {
		t.Errorf("a failure opens %q", got)
	}
	for path, want := range map[string]bool{"/settings": false, "/settings?saved=ai": false, "/settings?synced=all": true, "/settings?synced=hn": true} {
		if got := strings.Contains(l.Page(path), "data-syncing"); got != want {
			t.Errorf("%s is read again: %t", path, got)
		}
	}
}

func TestSubscriptionsAreSortedAsPreferredUntilADeviceChooses(t *testing.T) {
	l, open := testVisits(t)
	open("/r/delta", "")
	p, err := l.Store.Preferences(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	p.FollowsOrder = "title"
	if err := l.Store.SavePreferences(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	for cookie, want := range map[string][2]string{"": {"alpha", "A–Z"}, "other": {"alpha", "A–Z"}, "title": {"alpha", "A–Z"}, "liked": {"delta", "Most Liked"}} {
		request := httptest.NewRequest(http.MethodGet, "/", nil)
		if cookie != "" {
			request.AddCookie(&http.Cookie{Name: "follows", Value: cookie})
		}
		response := httptest.NewRecorder()
		l.Handler().ServeHTTP(response, request)
		page := response.Body.String()
		if first := sidebarSub.FindStringSubmatch(page); first == nil || first[1] != want[0] || !strings.Contains(page, `aria-current="true">`+want[1]+"<") {
			t.Errorf("with %q: got %q first", cookie, first)
		}
	}
}
