package store_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/store"
)

func TestPreferences(t *testing.T) {
	l := apptest.New(t)
	expect := func(want store.Preferences) {
		t.Helper()
		if got, err := l.Store.Preferences(t.Context()); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("got %+v, %v, want %+v", got, err, want)
		}
	}
	defaults := store.Preferences{Ranking: true, Briefing: true, BriefingHours: []int{5, 11, 17}, FollowsOrder: "liked", KeptApart: []string{"Music"}}
	expect(defaults)

	if err := l.Store.SavePreferences(t.Context(), store.Preferences{BriefingHours: []int{23, 0, 7, 7}, FollowsOrder: "title", KeptApart: []string{" Sleep ", "", "music", "Music", "Rock, Slow"}}); err != nil {
		t.Fatal(err)
	}
	saved := store.Preferences{BriefingHours: []int{0, 7, 23}, FollowsOrder: "title", KeptApart: []string{"Music", "Rock, Slow", "Sleep"}}
	expect(saved)

	// A wrong one changes nothing.
	for _, test := range []struct {
		hours []int
		order string
		want  error
	}{{nil, "liked", store.ErrHours}, {[]int{-1}, "liked", store.ErrHours}, {[]int{5, 24}, "liked", store.ErrHours}, {[]int{5}, "other", store.ErrOrder}} {
		if err := l.Store.SavePreferences(t.Context(), store.Preferences{BriefingHours: test.hours, FollowsOrder: test.order}); !errors.Is(err, test.want) {
			t.Errorf("%v and %q: got %v", test.hours, test.order, err)
		}
	}
	expect(saved)

	// One that was never chosen has its default.
	if err := l.Store.SetSetting(t.Context(), "preferences", `{"ranking":false}`); err != nil {
		t.Fatal(err)
	}
	defaults.Ranking = false
	expect(defaults)
	if err := l.Store.SetSetting(t.Context(), "preferences", `{"ranking":false,"kept_apart":null}`); err != nil {
		t.Fatal(err)
	}
	expect(defaults)

	// Keeping none apart is a choice too.
	defaults.KeptApart = nil
	if err := l.Store.SavePreferences(t.Context(), defaults); err != nil {
		t.Fatal(err)
	}
	defaults.KeptApart = []string{}
	expect(defaults)
	if value, err := l.Store.Setting(t.Context(), "preferences"); err != nil || !strings.Contains(value, `"kept_apart":[]`) {
		t.Errorf("kept %s, %v", value, err)
	}
}

func TestPreferredEntities(t *testing.T) {
	l := apptest.New(t)
	l.Choose(" weather.home ", []string{"calendar.personal", " ", "calendar.holidays", "calendar.personal"}, []string{"todo.reminders"})
	saved, err := l.Store.Preferences(t.Context())
	if err != nil || saved.WeatherEntity != "weather.home" || !reflect.DeepEqual(saved.CalendarEntities, []string{"calendar.personal", "calendar.holidays"}) || !reflect.DeepEqual(saved.TodoEntities, []string{"todo.reminders"}) {
		t.Errorf("got %+v, %v", saved, err)
	}
	for _, wrong := range []string{"home", "sensor.home", "weather.", "weather.home/../config", "weather.home?a=b", "weather.home\nweather.other", "Weather.Home", "weather.home.other", "weather.%2e"} {
		p := saved
		p.WeatherEntity = wrong
		if err := l.Store.SavePreferences(t.Context(), p); !errors.Is(err, store.ErrWeather) {
			t.Errorf("%q: got %v", wrong, err)
		}
	}
	for want, change := range map[error]func(*store.Preferences){
		store.ErrCalendars: func(p *store.Preferences) { p.CalendarEntities = []string{"calendar.personal", "todo.reminders"} },
		store.ErrTodos:     func(p *store.Preferences) { p.TodoEntities = []string{"calendar.personal"} },
	} {
		p := saved
		change(&p)
		if err := l.Store.SavePreferences(t.Context(), p); !errors.Is(err, want) {
			t.Errorf("got %v, want %v", err, want)
		}
	}
	if after, err := l.Store.Preferences(t.Context()); err != nil || !reflect.DeepEqual(after, saved) {
		t.Errorf("got %+v, %v", after, err)
	}
}
