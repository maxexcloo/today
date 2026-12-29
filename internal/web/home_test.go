package web_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
)

// daily is the briefing on a page, or "".
func daily(page string) string {
	_, rest, _ := strings.Cut(page, `<details class="briefing"`)
	shown, _, _ := strings.Cut(rest, "</details>")
	return shown
}

func TestBriefingHasTheDay(t *testing.T) {
	l, _ := apptest.WithHome(t)
	if err := l.Store.Save(t.Context(), store.Item{Source: "hn", ExternalID: "1", Title: "A story", URL: "https://example.com/1", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if daily(l.Page("/")) != "" {
		t.Error("there is a briefing before anything was read")
	}
	l.Home(false)
	expect := func(path string, wants ...string) {
		t.Helper()
		shown := daily(l.Page(path))
		if len(wants) == 0 && shown != "" {
			t.Errorf("%s: got %s", path, shown)
		}
		for _, want := range wants {
			if !strings.Contains(shown, want) {
				t.Errorf("%s: no %s in %s", path, want, shown)
			}
		}
	}
	day := []string{"Daily Briefing <small>1 Minute Ago", "<b>Partly Cloudy, 23°C</b> <span>10:00 am Dentist</span>", "<b>Reminders</b> <span>Water Plants</span>"}
	expect("/", day...)
	expect("/reddit", day...)
	// It heads the page, with the filters beside the stories they are for.
	for _, path := range []string{"/", "/reddit"} {
		_, page, _ := strings.Cut(l.Page(path), "<main")
		briefing, tools := strings.Index(page, `<details class="briefing"`), strings.Index(page, `<div class="tools`)
		if briefing < 0 || tools < briefing {
			t.Errorf("%s: the briefing is at %d and the filters at %d", path, briefing, tools)
		}
	}
	if strings.Contains(daily(l.Page("/")), "<ul>") {
		t.Error("there is an empty list")
	}
	for _, path := range []string{"/feeds", "/queue", "/r/one", "/reddit?t=week", "/front?day=2026-01-31", "/?from=100"} {
		expect(path)
	}

	// The AI's briefing follows, with its own age.
	l.SetModel("http://127.0.0.1:1")
	brief(t, l, time.Now().Add(-2*time.Hour))
	expect("/", "Daily Briefing <small>2 Hours Ago", day[1], day[2], "A tale.")
	change(t, l, func(p *store.Preferences) { p.Briefing = false })
	expect("/", day...)
	change(t, l, func(p *store.Preferences) { p.Briefing = true })

	// What is there is text, and a broken summary only leaves itself out.
	kept, _ := json.Marshal(integration.DaySummary{At: time.Now(), Events: []string{"<i>Party</i>"}})
	l.Do(`UPDATE settings SET value = ? WHERE name = 'homeassistant-day'`, string(kept))
	expect("/", `<span class="day"><span>&lt;i&gt;Party&lt;/i&gt;</span> </span>`)
	l.Do(`UPDATE settings SET value = 'broken' WHERE name = 'homeassistant-day'`)
	if expect("/", "A tale."); strings.Contains(daily(l.Page("/")), `class="day"`) {
		t.Error("a broken day is shown")
	}
	if code := l.Code("/api/briefing"); code != http.StatusOK {
		t.Errorf("got %d", code)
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
	if code, _, _ := postTo(bare, "/settings/preferences", url.Values{"follows": {"title"}, "weather": {""}}); code != http.StatusSeeOther {
		t.Errorf("got %d", code)
	}
	if p, err := bare.Store.Preferences(t.Context()); err != nil || p.WeatherEntity != "weather.home" {
		t.Errorf("a form without the entities left %+v, %v", p, err)
	}

	l, _ := apptest.WithHome(t)
	form := func(weather, calendars, todos string) url.Values {
		return url.Values{"follows": {"liked"}, "apart": {"Music"}, "weather": {weather}, "calendars": {calendars}, "todos": {todos}}
	}
	l.App.HomeAssistant.Everything()
	if code, to, _ := postTo(l, "/settings/preferences", form(" weather.garden ", "calendar.personal\r\n\r\ncalendar.holidays\r\ncalendar.personal\r\n", "todo.chores")); code != http.StatusSeeOther || to != "/settings?saved=1" {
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
	for _, path := range []string{"/", "/reddit", "/settings", "/api/briefing"} {
		shown += l.Page(path)
	}
	if strings.Contains(shown, apptest.HomeToken) {
		t.Error("the token is shown")
	}
}
