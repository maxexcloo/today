package web_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/config"
	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
)

// main is a page's own part, without the header, sidebar and player.
func main(page string) string {
	_, rest, _ := strings.Cut(page, "<main")
	shown, _, _ := strings.Cut(rest, "</main>")
	return shown
}

// headed are the headings on a page, in order, with where each leads.
func headed(page string) string {
	var headings []string
	for _, h := range regexp.MustCompile(`<h2>(?:<a href="([^"]*)">)?([^<]*)`).FindAllStringSubmatch(main(page), -1) {
		headings = append(headings, strings.TrimSpace(strings.TrimSpace(h[2])+" "+h[1]))
	}
	return strings.Join(headings, ", ")
}

// withEverything has something in each part of the Daily Briefing.
func withEverything(t *testing.T) (*apptest.Test, *apptest.HomeAssistant) {
	l, h := apptest.WithHome(t)
	home := l.Config.HomeAssistant
	l, _ = apptest.WithBooks(t)
	l.Config.HomeAssistant = home
	l.SetModel("http://127.0.0.1:1")
	l.Choose("weather.home", []string{"calendar.personal"}, []string{"todo.reminders"})
	l.Home(false)
	brief(t, l, time.Now().Add(-2*time.Hour))
	at := time.Now().Unix()
	l.Do(`INSERT INTO items (id, source, external_id, title, url, discussion_url, section, points, comments, picture, at, watch) VALUES
		(50, 'podcast', ?1, 'An episode begun', ?2, '', 'A Show', 0, 0, '', ?5, ''),
		(51, 'podcast', ?3, 'An episode next', ?4, '', 'A Show', 0, 0, '', ?5, 'later'),
		(52, 'stremio', 'movie:tt1', 'A film begun', 'https://web.stremio.com/#/detail/movie/tt1', '', ?6, 0, 0, '', ?5, '')`,
		apptest.UUID(1), store.EpisodeURL+apptest.UUID(1), apptest.UUID(2), store.EpisodeURL+apptest.UUID(2), at, store.StremioWatching)
	l.Do(`INSERT INTO episodes (item_id, show, length, position, audio, asked) VALUES (50, '', 600, 60, '', 0), (51, '', 600, 0, '', 0)`)
	l.Do(`INSERT INTO stremio (item_id, kind, queued) VALUES (52, 'movie', 1)`)
	return l, h
}

func TestHomeHasTheDayThenHighlightsThenWhatIsInProgress(t *testing.T) {
	l, h := withEverything(t)
	h.Said()
	page := l.Page("/")
	checkMarkup(t, "/", page)
	const rows = "Continue Reading /books, Continue Listening /queue/in-progress, Continue Watching /tv/continue-watching, Queue /queue"
	if got := headed(page); got != "Events, Reminders, Highlights, "+rows {
		t.Errorf("got %s", got)
	}
	at := -1
	for _, part := range []string{
		time.Now().Format("Monday, 2 January"), "Partly Cloudy, 23°C", "<li>10:00 am Dentist</li>", "<li>Water Plants</li>", "Highlights <small>2 Hours Ago</small>", `<li data-id="1" >`, "A tale.",
		"A Tale</a>", "An episode begun</a>", "A film begun</a>", `">Queue<svg`, "An episode next</a>", "A Plan</a>",
	} {
		next := strings.Index(main(page), part)
		if next <= at {
			t.Errorf("%s is missing or out of place", part)
		}
		at = next
	}
	for _, once := range []string{"A Tale</a>", "An episode begun</a>", "A film begun</a>"} {
		if strings.Count(page, once) != 1 {
			t.Errorf("%s is there %d times", once, strings.Count(page, once))
		}
	}
	for _, path := range []string{"/books", "/queue/in-progress", "/tv/continue-watching", "/queue"} {
		if code := l.Code(path); code != http.StatusOK {
			t.Errorf("%s gave %d", path, code)
		}
	}

	// It asks no service, counts no visit and marks nothing.
	if asked := h.Said(); len(asked) != 0 || len(l.Asked) != 0 {
		t.Errorf("asked for %q and %q", asked, l.Asked)
	}
	if n := l.Count(`SELECT (SELECT COUNT(*) FROM items WHERE read = 1) + (SELECT COUNT(*) FROM visits)`); n != 0 {
		t.Errorf("left %d marks", n)
	}

	// What is there is text, and a broken day only leaves itself out.
	kept, _ := json.Marshal(integration.DaySummary{At: time.Now(), Events: []string{"<i>Party</i>"}})
	l.Do(`UPDATE settings SET value = ? WHERE name = 'homeassistant-day'`, string(kept))
	if got := l.Page("/"); !strings.Contains(got, "<li>&lt;i&gt;Party&lt;/i&gt;</li>") || strings.Contains(got, "<h2>Reminders") {
		t.Errorf("got %s", main(got))
	}
	l.Do(`UPDATE settings SET value = 'broken' WHERE name = 'homeassistant-day'`)
	if got := headed(l.Page("/")); got != "Highlights, "+rows {
		t.Errorf("got %s", got)
	}
	if code := l.Code("/api/briefing"); code != http.StatusOK {
		t.Errorf("got %d", code)
	}
}

func TestHomeDoesWithoutAnyPart(t *testing.T) {
	const day, rows = "Events, Reminders", "Continue Reading /books, Continue Listening /queue/in-progress, Continue Watching /tv/continue-watching, Queue /queue"
	for name, test := range map[string]struct {
		without func(*apptest.Test)
		want    string
	}{
		"no AI":               {func(l *apptest.Test) { l.Config.OpenAI = config.OpenAI{}; l.Build() }, day + ", " + rows},
		"the briefing is off": {func(l *apptest.Test) { change(t, l, func(p *store.Preferences) { p.Briefing = false }) }, day + ", " + rows},
		"an old briefing":     {func(l *apptest.Test) { brief(t, l, time.Now().AddDate(0, 0, -3)) }, day + ", " + rows},
		"no Home Assistant":   {func(l *apptest.Test) { l.Config.HomeAssistant = config.Service{}; l.Build() }, "Highlights, " + rows},
		"yesterday's day": {func(l *apptest.Test) {
			l.Do(`UPDATE settings SET value = '{"at":"2026-01-31T00:00:00Z","weather":"Old"}' WHERE name = 'homeassistant-day'`)
		}, "Highlights, " + rows},
		"no BookOrbit": {func(l *apptest.Test) { l.Config.BookOrbit = config.BookOrbit{}; l.Build() },
			day + ", Highlights, " + strings.TrimPrefix(rows, "Continue Reading /books, ")},
		"nothing in progress": {func(l *apptest.Test) {
			l.Do(`UPDATE episodes SET position = 0`)
			l.Do(`UPDATE stremio SET queued = 0`)
			l.Do(`UPDATE books SET status = ''`)
		},
			day + ", Highlights, Queue /queue"},
		"only the day": {func(l *apptest.Test) { l.Do(`UPDATE settings SET value = '' WHERE name = 'briefing'`); empties(l) }, day},
		"only highlights": {func(l *apptest.Test) {
			l.Do(`UPDATE settings SET value = '' WHERE name = 'homeassistant-day'`)
			empties(l)
		}, "Highlights"},
	} {
		l, _ := withEverything(t)
		test.without(l)
		page := l.Page("/")
		checkMarkup(t, name, page)
		if got := headed(page); got != test.want {
			t.Errorf("%s: got %s, want %s", name, got, test.want)
		}
		if strings.Contains(main(page), "<ul></ul>") || strings.Contains(main(page), "empty") {
			t.Errorf("%s: got an empty part in %s", name, main(page))
		}
	}

	// With nothing at all it leads elsewhere.
	page := main(apptest.New(t).Page("/"))
	if !strings.Contains(page, `<a href="/hn">Hacker News</a><a href="/settings">Settings</a>`) || strings.Count(page, "<h2>") != 1 || strings.Contains(page, "agenda") {
		t.Errorf("got %s", page)
	}
}

// empties leaves nothing in progress or in Queue.
func empties(l *apptest.Test) {
	l.Do(`UPDATE episodes SET position = 0`)
	l.Do(`UPDATE stremio SET queued = 0`)
	l.Do(`UPDATE books SET status = ''`)
	l.Do(`UPDATE items SET watch = ''`)
}

func TestHomeHidesWhatWasRead(t *testing.T) {
	l, _ := withEverything(t)
	l.Do(`UPDATE items SET read = 1`)
	if page := l.Page("/"); !strings.Contains(page, `<li data-id="1" class="read">`) || !strings.Contains(page, "An episode next") {
		t.Errorf("got %s", main(page))
	}
	page := l.Page("/?hide=read")
	if got := headed(page); got != "Events, Reminders, Continue Reading /books?unread=1, Continue Listening /queue/in-progress?unread=1, Continue Watching /tv/continue-watching?unread=1" {
		t.Errorf("got %s", got)
	}
	if !strings.Contains(page, `<a class="on reading" href="/" aria-label="Show Read"`) || !strings.Contains(page, `<a href="/hn?unread=1" `) {
		t.Error("Hide Read isn't kept, or can't be turned off")
	}
	empties(l)
	l.Do(`UPDATE settings SET value = '' WHERE name = 'homeassistant-day'`)
	if page := main(l.Page("/?hide=read")); !strings.Contains(page, "All Caught Up") || !strings.Contains(page, `<a href="/">Show Read</a>`) {
		t.Errorf("got %s", page)
	}
}

func TestHackerNewsLeftHome(t *testing.T) {
	l, _ := withEverything(t)
	l.Do(`INSERT INTO items (id, source, external_id, title, url, discussion_url, section, points, comments, picture, at) VALUES (60, 'reddit', 'p', 'A post', 'https://example.com/p', '', 'one', 1, 1, '', ?)`, time.Now().Unix())
	for from, want := range map[string]string{
		"/?top=10": "/hn?top=10", "/?sort=top": "/hn?sort=top", "/?unread=1": "/hn?unread=1", "/?at=1": "/hn?at=1", "/?day=2026-01-31": "/hn?day=2026-01-31",
		"/?from=100": "/hn?from=100", "/?view=cards": "/hn?view=cards", "/?unread=1&top=half&sort=top": "/hn?sort=top&top=half&unread=1", "/hn?at=1": "/hn", "/?theme=dark": "/",
	} {
		response := httptest.NewRecorder()
		l.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, from, nil))
		if got := response.Header().Get("Location"); response.Code != http.StatusSeeOther || got != want {
			t.Errorf("%s: got %d to %s, want %s", from, response.Code, got, want)
		}
	}
	day := time.Now().AddDate(0, 0, -5)
	l.Do(`INSERT INTO items (id, source, external_id, title, url, discussion_url, section, points, comments, picture, at) VALUES (61, 'hn', 'old', 'An old story', 'https://example.com/old', '', '', 1, 1, '', ?)`, day.Unix())
	if page := l.Page("/hn?day=" + day.Format(time.DateOnly)); !strings.Contains(page, "An old story") {
		t.Error("a day's address doesn't show it")
	}
	// Those pages have only their stories.
	for path, title := range map[string]string{"/hn": "A story", "/reddit": "A post"} {
		page := main(l.Page(path))
		if !strings.Contains(page, title) {
			t.Errorf("%s lacks its stories", path)
		}
		for _, gone := range []string{"briefing", "A tale.", "Partly Cloudy", "Dentist", "Water Plants"} {
			if strings.Contains(page, gone) {
				t.Errorf("%s has %s", path, gone)
			}
		}
	}
	// The sidebar has the page above Feeds.
	places := apptest.Sidebar.FindString(l.Page("/"))
	if home, hn := strings.Index(places, `<a href="/"  aria-current="page">`), strings.Index(places, `<a href="/hn" `); home < 0 || hn < home {
		t.Errorf("got %s", places)
	}
}

func TestAPIAndMCPHaveTheDay(t *testing.T) {
	l, h := apptest.WithHome(t)
	answers := func() map[string]map[string]json.RawMessage {
		all := map[string]map[string]json.RawMessage{}
		for name, text := range map[string]string{"api": l.Page("/api/briefing"), "mcp": use(t, l, "get_briefing", `{}`, false)} {
			var answer map[string]json.RawMessage
			if err := json.Unmarshal([]byte(text), &answer); err != nil {
				t.Fatal(err)
			}
			all[name] = answer
		}
		return all
	}
	for name, answer := range answers() {
		if day, ok := answer["day"]; ok {
			t.Errorf("%s: got %s before anything was read", name, day)
		}
	}
	want, _ := l.Home(false)
	h.Said()
	for name, answer := range answers() {
		var got integration.DaySummary
		if err := json.Unmarshal(answer["day"], &got); err != nil || !reflect.DeepEqual(got, want) || !strings.Contains(string(answer["day"]), `Z"`) {
			t.Errorf("%s: got %s, %v", name, answer["day"], err)
		}
	}
	if asked := h.Said(); len(asked) != 0 {
		t.Errorf("asked for %q", asked)
	}
	for with, app := range map[bool]*apptest.Test{true: l, false: apptest.New(t)} {
		if listed := send(t, app, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, http.StatusOK); strings.Contains(string(listed.Result), "today's weather") != with {
			t.Errorf("with Home Assistant %v: got %s", with, listed.Result)
		}
	}
}

func TestSettingsHomeAssistant(t *testing.T) {
	bare := apptest.New(t)
	if page := bare.Page("/settings"); strings.Contains(page, `name="weather"`) || !strings.Contains(page, "<code>HOME_ASSISTANT_URL</code>, <code>HOME_ASSISTANT_TOKEN</code>") {
		t.Error("entities are offered without Home Assistant")
	}
	bare.Choose("weather.home", nil, nil)
	if code, _, _ := postTo(bare, "/settings/preferences", url.Values{"id": {"homeassistant"}, "weather": {""}}); code != http.StatusNotFound {
		t.Errorf("got %d", code)
	}
	if p, err := bare.Store.Preferences(t.Context()); err != nil || p.WeatherEntity != "weather.home" {
		t.Errorf("a form without the entities left %+v, %v", p, err)
	}

	l, _ := apptest.WithHome(t)
	form := func(weather, calendars, todos string) url.Values {
		return url.Values{"id": {"homeassistant"}, "weather": {weather}, "calendars": {calendars}, "todos": {todos}}
	}
	l.App.HomeAssistant.Everything()
	if code, to, _ := postTo(l, "/settings/preferences", form(" weather.garden ", "calendar.personal\r\n\r\ncalendar.holidays\r\ncalendar.personal\r\n", "todo.chores")); code != http.StatusSeeOther || to != "/settings?saved=homeassistant" {
		t.Errorf("got %d to %q", code, to)
	}
	if !l.App.HomeAssistant.Everything() {
		t.Error("the entities aren't read once chosen")
	}
	page := l.Page("/settings")
	for _, want := range []string{`name="weather" value="weather.garden"`, "calendar.personal\ncalendar.holidays</textarea>", "todo.chores</textarea>"} {
		if !strings.Contains(page, want) {
			t.Errorf("no %s in %s", want, page)
		}
	}
	saved, err := l.Store.Preferences(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for want, wrong := range map[string]url.Values{
		"Weather Entity needs an entity ID such as weather.home": form("sensor.home", "", ""),
		"Calendar Entities needs an entity ID":                   form("", "calendar.personal\ncalendar.a/../b", ""),
		"Reminder Lists needs an entity ID":                      form("", "", `todo.<b>`),
	} {
		code, _, page := postTo(l, "/settings/preferences", wrong)
		if code != http.StatusBadRequest || !strings.Contains(page, want) || strings.Contains(page, "todo.<b>") {
			t.Errorf("%v: got %d", wrong, code)
		}
	}
	if after, err := l.Store.Preferences(t.Context()); err != nil || !reflect.DeepEqual(after, saved) || l.App.HomeAssistant.Everything() {
		t.Errorf("a refused form left %+v, %v", after, err)
	}
}

func TestHomeAssistantTokenIsNeverShown(t *testing.T) {
	l, h := apptest.WithHome(t)
	l.Home(false)
	h.Broken = []string{"weather.home"}
	l.App.HomeAssistant.Note(0, l.App.HomeAssistant.Update(t.Context()))
	_, cards := serviceCards(l.Page("/settings"))
	if card := cards["Home Assistant"]; !strings.Contains(card, ">Not Updating<") || !strings.Contains(card, "weather.home answered 502 Bad Gateway") || !strings.Contains(card, "Sync Now") {
		t.Errorf("got %s", card)
	}
	shown := use(t, l, "get_briefing", `{}`, false)
	for _, path := range []string{"/", "/hn", "/reddit", "/settings", "/api/briefing"} {
		shown += l.Page(path)
	}
	if strings.Contains(shown, apptest.HomeToken) {
		t.Error("the token is shown")
	}
}
