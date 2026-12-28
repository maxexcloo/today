package homeassistant_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/config"
	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
)

// on is a time on a day counted from today.
func on(days, hour int) string {
	return store.Midnight(time.Now()).AddDate(0, 0, days).Add(time.Duration(hour) * time.Hour).Format(time.RFC3339)
}

func date(days int) string { return time.Now().AddDate(0, 0, days).Format(time.DateOnly) }

func event(summary, start, end string) string {
	name := func(at string) string {
		if len(at) == len(time.DateOnly) {
			return "date"
		}
		return "dateTime"
	}
	return fmt.Sprintf(`{"summary":%q,"start":{%q:%q},"end":{%q:%q}}`, summary, name(start), start, name(end), end)
}

func reminder(summary, due string) string {
	return fmt.Sprintf(`{"summary":%q,"uid":"1","status":"needs_action","due":%s}`, summary, due)
}

func list(each ...string) string { return "[" + strings.Join(each, ",") + "]" }

func expect(t *testing.T, name string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s: got %q, want %q", name, got, want)
	}
}

func TestDayIsRead(t *testing.T) {
	l, h := apptest.WithHome(t)
	day, _ := l.Home(false)
	want := integration.DaySummary{At: day.At, Weather: "Partly Cloudy, 23°C", Events: []string{"10:00 am Dentist"}, Reminders: []string{"Water Plants"}}
	if !reflect.DeepEqual(day, want) || time.Since(day.At) > time.Minute {
		t.Errorf("got %+v", day)
	}
	query := url.Values{"start": {on(0, 0)}, "end": {store.Midnight(time.Now()).AddDate(0, 0, 1).Format(time.RFC3339)}}
	expect(t, "asked", h.Said(), []string{
		"GET /api/states/weather.home",
		"GET /api/calendars/calendar.personal?" + query.Encode(),
		`POST /api/services/todo/get_items?return_response=true {"entity_id":"todo.reminders","status":["needs_action"]}`,
	})
}

func TestWeather(t *testing.T) {
	l, h := apptest.WithHome(t)
	for answer, want := range map[string]string{
		`{"state":"sunny","attributes":{"temperature":-0.4,"temperature_unit":"°F"}}`:     "Sunny, 0°F",
		`{"state":"clear-night","attributes":{"temperature":7.5}}`:                        "Clear Night, 8°",
		`{"state":"lightning-rainy","attributes":{"temperature":null}}`:                   "Lightning & Rain",
		`{"state":"unknown","attributes":{"temperature":20,"temperature_unit":"°C"}}`:     "",
		`{"state":"unavailable","attributes":{"temperature":20,"temperature_unit":"°C"}}`: "",
	} {
		h.Answers["weather.home"] = answer
		if day, _ := l.Home(false); day.Weather != want {
			t.Errorf("%s: got %q", answer, day.Weather)
		}
	}
	for _, answer := range []string{`{}`, `[]`, `<html>`} {
		h.Answers["weather.home"] = answer
		if _, said := l.Home(true); said != "weather.home has no weather in its answer" {
			t.Errorf("%s: said %q", answer, said)
		}
	}
}

func TestEvents(t *testing.T) {
	l, h := apptest.WithHome(t)
	l.Choose("", []string{"calendar.personal", "calendar.holidays"}, nil)
	h.Answers["calendar.holidays"] = list(event("Public Holiday", date(0), date(1)), event("Yesterday's", date(-1), date(0)), event("Tomorrow's", date(1), date(2)))
	h.Answers["calendar.personal"] = list(
		event("Late", on(0, 21), on(0, 22)), event("Early\n  Start", on(0, 9), on(0, 10)), event("public holiday", date(0), date(1)),
		event("Trip", on(-1, 8), on(1, 8)), event("Overnight", on(-1, 20), on(0, 0)), event(" ", date(0), date(1)), event("Undated", "", ""),
	)
	day, _ := l.Home(false)
	expect(t, "events", day.Events, []string{"Public Holiday", "Trip", "9:00 am Early Start", "9:00 pm Late"})

	// The first five are shown, and long ones are cut.
	h.Answers["calendar.holidays"] = list()
	var many []string
	for n := range 7 {
		many = append(many, event(fmt.Sprint("Event ", n), on(0, 9+n), on(0, 10+n)))
	}
	many[0] = event(strings.Repeat("é", 200), on(0, 9), on(0, 10))
	h.Answers["calendar.personal"] = list(many...)
	day, _ = l.Home(false)
	expect(t, "many", day.Events, []string{"9:00 am " + strings.Repeat("é", 79) + "…", "10:00 am Event 1", "11:00 am Event 2", "12:00 pm Event 3", "1:00 pm Event 4", "+2 more"})
}

func TestRemindersAreDueOrOverdue(t *testing.T) {
	l, h := apptest.WithHome(t)
	l.Choose("", nil, []string{"todo.reminders", "todo.chores"})
	quoted := func(at string) string { return `"` + at + `"` }
	h.Answers["todo.reminders"] = list(
		reminder("Some Day", "null"), `{"summary":"No Date"}`, reminder("Tomorrow", quoted(date(1))), reminder("Later", quoted(on(1, 0))),
		reminder("Call", quoted(on(0, 17))), reminder("Today", quoted(date(0))), reminder("Old", quoted(date(-3))), reminder("Odd", `"soon"`),
	)
	h.Answers["todo.chores"] = list(reminder("today", quoted(date(0))), reminder("Last Night", quoted(on(-1, 20))))
	day, _ := l.Home(false)
	expect(t, "reminders", day.Reminders, []string{"Old (Overdue)", "Last Night (Overdue)", "Today", "5:00 pm Call"})

	var many []string
	for n := range 40 {
		many = append(many, reminder(fmt.Sprintf("Job %02d", n), quoted(date(0))))
	}
	h.Answers["todo.reminders"], h.Answers["todo.chores"] = list(many...), list()
	day, _ = l.Home(false)
	expect(t, "many", day.Reminders, []string{"Job 00", "Job 01", "Job 02", "Job 03", "Job 04", "+35 more"})
}

func TestWhatFailsLeavesTheRest(t *testing.T) {
	l, h := apptest.WithHome(t)
	whole, _ := l.Home(false)
	h.Broken = []string{"calendar.personal"}
	h.Answers["weather.home"] = `{"state":"rainy","attributes":{}}`
	partial, said := l.Home(true)
	if said != "calendar.personal answered 502 Bad Gateway" || partial.Weather != "Rainy" || partial.Events != nil || !slices.Equal(partial.Reminders, whole.Reminders) {
		t.Errorf("got %+v and %q", partial, said)
	}

	// Once nothing answers, the last summary stays.
	h.Broken = []string{"weather.home", "calendar.personal", "todo.reminders"}
	if day, _ := l.Home(true); !reflect.DeepEqual(day, partial) {
		t.Errorf("got %+v, want %+v", day, partial)
	}
	delete(h.Answers, "todo.reminders")
	h.Broken = nil
	if _, said := l.Home(true); said != "todo.reminders answered 404 Not Found" {
		t.Errorf("said %q", said)
	}

	// A refused token isn't tried again for each entity.
	h.Refuses = true
	h.Said()
	if day, said := l.Home(true); day.Weather != "Rainy" || said != "answered 401 Unauthorized" || len(h.Said()) != 1 {
		t.Errorf("got %+v and %q", day, said)
	}
}

func TestOnlyTodayIsGiven(t *testing.T) {
	l, _ := apptest.WithHome(t)
	midnight := store.Midnight(time.Now())
	for at, want := range map[time.Time]string{midnight: "Sunny", midnight.Add(-time.Second): ""} {
		kept, _ := json.Marshal(integration.DaySummary{At: at, Weather: "Sunny"})
		if err := l.Store.SetSetting(t.Context(), "homeassistant-day", string(kept)); err != nil {
			t.Fatal(err)
		}
		if day, err := l.App.HomeAssistant.Day(t.Context()); err != nil || day.Weather != want || day.At.IsZero() != (want == "") {
			t.Errorf("%v: got %+v, %v", at, day, err)
		}
	}
}

func TestNothingIsAskedWithoutEntities(t *testing.T) {
	l, h := apptest.WithHome(t)
	l.Home(false)
	h.Said()
	l.Choose("", nil, nil)
	if day, _ := l.Home(false); !day.Empty() || len(h.Said()) != 0 {
		t.Errorf("got %+v", day)
	}
	// Nor for an ID that could lead elsewhere, had one been kept.
	if err := l.Store.SetSetting(t.Context(), "preferences", `{"weather_entity":"weather.home/../../config"}`); err != nil {
		t.Fatal(err)
	}
	if l.Home(true); len(h.Said()) != 0 {
		t.Error("asked for another address")
	}
}

func TestTheTokenStaysHere(t *testing.T) {
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	l, h := apptest.WithHome(t)
	h.Broken = []string{"weather.home", "calendar.personal", "todo.reminders"}
	_, said := l.Home(true)
	if text := logged.String() + said; strings.Contains(text, apptest.HomeToken) || !strings.Contains(text, "502") {
		t.Errorf("said %s", text)
	}

	followed := false
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { followed = true }))
	t.Cleanup(elsewhere.Close)
	redirects := httptest.NewServer(http.RedirectHandler(elsewhere.URL, http.StatusTemporaryRedirect))
	t.Cleanup(redirects.Close)
	l.Config.HomeAssistant = config.Service{Key: apptest.HomeToken, URL: redirects.URL}
	l.Build()
	if l.Home(true); followed {
		t.Error("a redirect was followed")
	}
}
