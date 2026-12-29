package web

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
)

// service is an integration as Settings shows it. Nothing here holds a secret, only the names of the
// environment variables for them.
type service struct {
	integration.Meta
	integration.Status
	State       string // Its badge.
	Connected   bool
	Connect     integration.Prompt // Empty when there is nothing to connect now.
	Disconnects bool
	Hides       bool // Whether its lists aren't shown while it is disconnected.
}

// Both parts have these.
func (s service) ID() string   { return s.Meta.ID }
func (s service) Name() string { return s.Meta.Name }

// Upcoming is the time of the next sync, or "" when none is planned or it is running.
func (s service) Upcoming() string {
	if !s.Connected || !s.Next.After(time.Now()) {
		return ""
	}
	return s.Next.Local().Format("3:04 pm")
}

// services are every integration, set up or not, from A to Z.
func (s *server) services(ctx context.Context) []service {
	var services []service
	for _, each := range s.registry.All() {
		m := each.Meta()
		shown := service{Meta: m, Status: each.Status(), Connected: s.registry.Connected(ctx, m.ID)}
		connector, connects := each.(integration.Connector)
		_, disconnects := each.(integration.Disconnector)
		_, shown.Hides = each.(integration.Shelf)
		shown.Disconnects = shown.Connected && disconnects
		switch {
		case !m.Configured:
			shown.State = "Not Configured"
		case !shown.Connected:
			shown.State = "Not Connected"
			if connects {
				shown.Connect = connector.Prompt()
			}
		case shown.Failed:
			shown.State = "Not Updating"
		case connects || len(m.Env) > 0:
			shown.State = "Connected"
		default:
			shown.State = "Active" // It has no account to connect.
		}
		services = append(services, shown)
	}
	slices.SortFunc(services, func(x, y service) int {
		return cmp.Compare(strings.ToLower(x.Name()), strings.ToLower(y.Name()))
	})
	return services
}

// typed are the preferences as their form has them.
type typed struct {
	store.Preferences
	Hours, Apart, Calendars, Todos string
}

func typedFrom(p store.Preferences) typed {
	var hours []string
	for _, hour := range p.BriefingHours {
		hours = append(hours, strconv.Itoa(hour))
	}
	return typed{
		Preferences: p, Hours: strings.Join(hours, ", "), Apart: strings.Join(p.KeptApart, "\n"),
		Calendars: strings.Join(p.CalendarEntities, "\n"), Todos: strings.Join(p.TodoEntities, "\n"),
	}
}

func (s *server) settings(w http.ResponseWriter, r *http.Request) {
	p, err := s.store.Preferences(r.Context())
	if err != nil {
		fail(w, err)
		return
	}
	s.showSettings(w, r, http.StatusOK, typedFrom(p), "")
}

// notice says what a button on Settings did, from the address it went back to.
func (s *server) notice(query url.Values) string {
	name := func(key string) string { return s.registry.Name(query.Get(key)) }
	switch {
	case query.Get("saved") == "1":
		return "Preferences Saved"
	case query.Get("synced") == "all":
		return "Syncing Everything Now"
	case name("synced") != "":
		return "Syncing " + name("synced") + " Now"
	case name("disconnected") != "":
		return name("disconnected") + " Disconnected"
	}
	return ""
}

func (s *server) showSettings(w http.ResponseWriter, r *http.Request, code int, p typed, failed string) {
	// The page has no stories to list or zoom.
	look, done := s.chooseLook(w, r, view{}, "view", "zoom")
	if done {
		return
	}
	places, err := s.places(r, view{}, "", store.Midnight(time.Now()))
	if err != nil {
		fail(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	s.render(w, "settings.gohtml", map[string]any{
		"AI": s.registry.Has(integration.AI), "Failed": failed, "Home": s.registry.Has(integration.HomeAssistant), "Look": look, "Notice": s.notice(r.URL.Query()),
		"Places": places, "Preferences": p, "Services": s.services(r.Context()), "Title": "Settings · Today",
	})
}

// syncNow asks the service posted to sync soon, or every one without an ID.
func (s *server) syncNow(w http.ResponseWriter, r *http.Request) {
	id := r.FormValue("id")
	if id == "" {
		s.registry.SyncNow()
		http.Redirect(w, r, "/settings?synced=all", http.StatusSeeOther)
		return
	}
	if !s.registry.Connected(r.Context(), id) {
		fail(w, sql.ErrNoRows)
		return
	}
	s.registry.SyncNow(id)
	http.Redirect(w, r, "/settings?"+url.Values{"synced": {id}}.Encode(), http.StatusSeeOther)
}

// disconnect signs out of the service posted. What was stored from it stays.
func (s *server) disconnect(w http.ResponseWriter, r *http.Request) {
	id := r.FormValue("id")
	disconnector, ok := integration.Find[integration.Disconnector](s.registry, id)
	if !ok {
		fail(w, sql.ErrNoRows)
		return
	}
	if err := disconnector.Disconnect(r.Context()); err != nil {
		fail(w, err)
		return
	}
	http.Redirect(w, r, "/settings?"+url.Values{"disconnected": {id}}.Encode(), http.StatusSeeOther)
}

// savePreferences keeps the form, or shows it again as typed with what is wrong.
func (s *server) savePreferences(w http.ResponseWriter, r *http.Request) {
	before, err := s.store.Preferences(r.Context())
	if err != nil {
		fail(w, err)
		return
	}
	p := typedFrom(before)
	p.FollowsOrder, p.Apart = r.FormValue("follows"), r.FormValue("apart")
	p.KeptApart = strings.Split(p.Apart, "\n")
	ai := s.registry.Has(integration.AI)
	if ai { // Without it the form doesn't have these, which mustn't turn them off.
		p.Ranking, p.Briefing, p.Hours = r.FormValue("ranking") == "1", r.FormValue("briefing") == "1", r.FormValue("hours")
		p.BriefingHours = nil
		for _, word := range strings.FieldsFunc(p.Hours, func(r rune) bool { return r == ',' || r == ' ' }) {
			hour, err := strconv.Atoi(word)
			if err != nil {
				hour = -1 // Which is refused.
			}
			p.BriefingHours = append(p.BriefingHours, hour)
		}
	}
	home := s.registry.Has(integration.HomeAssistant)
	if home { // As above.
		p.WeatherEntity, p.Calendars, p.Todos = r.FormValue("weather"), r.FormValue("calendars"), r.FormValue("todos")
		p.CalendarEntities, p.TodoEntities = strings.Split(p.Calendars, "\n"), strings.Split(p.Todos, "\n")
	}
	refuse := func(why string) {
		s.showSettings(w, r, http.StatusBadRequest, p, "Preferences weren't saved. "+why)
	}
	err = s.store.SavePreferences(r.Context(), p.Preferences)
	switch {
	case errors.Is(err, store.ErrHours):
		refuse("Choose briefing hours from 0 to 23, such as 5, 11, 17.")
		return
	case errors.Is(err, store.ErrWeather):
		refuse("Weather Entity needs an entity ID such as weather.home.")
		return
	case errors.Is(err, store.ErrCalendars):
		refuse("Calendar Entities needs an entity ID such as calendar.personal on each line.")
		return
	case errors.Is(err, store.ErrTodos):
		refuse("Reminder Lists needs an entity ID such as todo.reminders on each line.")
		return
	case errors.Is(err, store.ErrOrder):
		http.Error(w, "Bad request", http.StatusBadRequest)
		return
	case err != nil:
		fail(w, err)
		return
	}
	after, err := s.store.Preferences(r.Context())
	if err != nil {
		log.Printf("Preferences: %v", err)
	}
	// What was turned on or is now due needn't wait for the next hour.
	if ai && fmt.Sprint(before.Ranking, before.Briefing, before.BriefingHours) != fmt.Sprint(after.Ranking, after.Briefing, after.BriefingHours) {
		s.registry.SyncNow(integration.AI)
	}
	if home {
		s.registry.SyncNow(integration.HomeAssistant)
	}
	http.Redirect(w, r, "/settings?saved=1", http.StatusSeeOther)
}
