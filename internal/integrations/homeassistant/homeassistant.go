// Package homeassistant brings the reader's day from Home Assistant: its weather, events and reminders. It only
// reads: nothing is changed there.
package homeassistant

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/maxexcloo/today/internal/config"
	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
)

const (
	every    = 15 * time.Minute
	maxRunes = 80 // In each event and reminder.
	maxShown = 5  // Events, and as many reminders.
	setting  = "homeassistant-day"
)

// Service is the reader's Home Assistant.
type Service struct {
	*integration.Job
	client *http.Client
	conf   config.Service
	store  *store.Store
}

// New is one that isn't started yet.
func New(conf config.Service, client *http.Client, st *store.Store) *Service {
	own := *client
	// Home Assistant has no reason to send the token anywhere else.
	own.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	s := &Service{client: &own, conf: conf, store: st}
	s.Job = integration.NewJob(integration.HomeAssistant, "Home Assistant", every, s.Update)
	return s
}

// Meta describes it.
func (s *Service) Meta() integration.Meta {
	return integration.Meta{ID: integration.HomeAssistant, Name: "Home Assistant", Configured: s.conf.URL != "",
		Env: []string{"HOME_ASSISTANT_URL", "HOME_ASSISTANT_TOKEN"}}
}

// Connected is whether it is set up, as its token is its sign-in.
func (s *Service) Connected(context.Context) bool { return s.conf.URL != "" }

// Day is today's last summary, or an empty one when none was made today.
func (s *Service) Day(ctx context.Context) (integration.DaySummary, error) {
	value, err := s.store.Setting(ctx, setting)
	if err != nil || value == "" {
		return integration.DaySummary{}, err
	}
	var day integration.DaySummary
	if err := json.Unmarshal([]byte(value), &day); err != nil {
		return integration.DaySummary{}, err
	}
	if day.At.Before(store.Midnight(time.Now())) {
		return integration.DaySummary{}, nil
	}
	return day, nil
}

// Update reads the entities chosen in Settings. What answers is kept when others fail, and the last summary is
// when all do. Preferences only ever gives well-formed IDs, so none can lead to another address.
func (s *Service) Update(ctx context.Context) error {
	p, err := s.store.Preferences(ctx)
	if err != nil {
		return err
	}
	now := time.Now()
	day := integration.DaySummary{At: now.UTC().Truncate(time.Second)}
	var events, reminders []entry
	var failed []error
	asked, refused := 0, false
	read := func(id string, ask func() error) {
		if refused {
			return
		}
		asked++
		err := ask()
		var status *integration.StatusError
		if integration.IsStatus(err, http.StatusUnauthorized) {
			refused = true // Home Assistant can ban an address that keeps trying.
		} else if errors.As(err, &status) {
			log.Printf("Home Assistant: %v", err)
			err = fmt.Errorf("%s %s", id, integration.Explain(err)) // So that Settings says which.
		}
		if err != nil {
			failed = append(failed, err)
		}
	}
	if id := p.WeatherEntity; id != "" {
		read(id, func() (err error) {
			day.Weather, err = s.weather(ctx, id)
			return err
		})
	}
	for _, id := range p.CalendarEntities {
		read(id, func() error {
			found, err := s.events(ctx, id, store.Midnight(now))
			events = append(events, found...)
			return err
		})
	}
	for _, id := range p.TodoEntities {
		read(id, func() error {
			found, err := s.reminders(ctx, id, store.Midnight(now))
			reminders = append(reminders, found...)
			return err
		})
	}
	if asked > 0 && len(failed) == asked {
		return errors.Join(failed...)
	}
	day.Events, day.Reminders = concise(events), concise(reminders)
	encoded, err := json.Marshal(day)
	if err != nil {
		return err
	}
	return errors.Join(append(failed, s.store.SetSetting(ctx, setting, string(encoded)))...)
}

func (s *Service) request(ctx context.Context, method, path string, body any) ([]byte, error) {
	return integration.Request(ctx, s.client, method, s.conf.URL+path, http.Header{"Authorization": {"Bearer " + s.conf.Key}}, body)
}

// conditions are the names of those that aren't words with dashes between them.
var conditions = map[string]string{
	"lightning-rainy": "Lightning & Rain",
	"partlycloudy":    "Partly Cloudy",
	"snowy-rainy":     "Snow & Rain",
	"windy-variant":   "Windy & Cloudy",
}

// weather is such as "Partly Cloudy, 23°C", or "" while the entity has none.
func (s *Service) weather(ctx context.Context, id string) (string, error) {
	content, err := s.request(ctx, http.MethodGet, "/api/states/"+id, nil)
	if err != nil {
		return "", err
	}
	var answer struct {
		State      string
		Attributes struct {
			Temperature *float64
			Unit        string `json:"temperature_unit"`
		}
	}
	if json.Unmarshal(content, &answer) != nil || answer.State == "" {
		return "", fmt.Errorf("%s has no weather in its answer", id)
	}
	if answer.State == "unknown" || answer.State == "unavailable" {
		return "", nil
	}
	said := conditions[answer.State]
	if said == "" {
		words := strings.FieldsFunc(answer.State, func(r rune) bool { return r == '-' || r == '_' || r == ' ' })
		for n, word := range words {
			letters := []rune(word)
			words[n] = strings.ToUpper(string(letters[:1])) + string(letters[1:])
		}
		said = strings.Join(words, " ")
	}
	if t := answer.Attributes.Temperature; t != nil {
		said += fmt.Sprintf(", %d%s", int(math.Round(*t)), cmp.Or(answer.Attributes.Unit, "°"))
	}
	return short(said), nil
}

// entry is an event or a reminder, with when it comes among the others.
type entry struct {
	at   time.Time
	text string
}

// events are a calendar's for the day that starts at midnight. Those that last all day, or began on an earlier
// one, have no time.
func (s *Service) events(ctx context.Context, id string, today time.Time) ([]entry, error) {
	tomorrow := today.AddDate(0, 0, 1)
	query := url.Values{"start": {today.Format(time.RFC3339)}, "end": {tomorrow.Format(time.RFC3339)}}
	content, err := s.request(ctx, http.MethodGet, "/api/calendars/"+id+"?"+query.Encode(), nil)
	if err != nil {
		return nil, err
	}
	type edge struct{ Date, DateTime string }
	var answer []struct {
		Summary    string
		Start, End edge
	}
	if json.Unmarshal(content, &answer) != nil || answer == nil {
		return nil, fmt.Errorf("%s has no events in its answer", id)
	}
	var events []entry
	for _, e := range answer {
		start, timed, known := parse(cmp.Or(e.Start.DateTime, e.Start.Date))
		end, _, ends := parse(cmp.Or(e.End.DateTime, e.End.Date))
		text := short(e.Summary)
		if text == "" || !known || !start.Before(tomorrow) || start.Before(today) && ends && !end.After(today) {
			continue
		}
		if start.Before(today) {
			start, timed = today, false
		}
		if timed {
			text = clock(start) + " " + text
		}
		events = append(events, entry{start, text})
	}
	return events, nil
}

// reminders are a list's that are due on the day that starts at midnight, or were before it. Those without a date
// are left out, as there can be any number of them.
func (s *Service) reminders(ctx context.Context, id string, today time.Time) ([]entry, error) {
	content, err := s.request(ctx, http.MethodPost, "/api/services/todo/get_items?return_response=true",
		integration.Object{"entity_id": id, "status": []string{"needs_action"}})
	if err != nil {
		return nil, err
	}
	var answer struct {
		Response map[string]struct {
			Items []struct{ Summary, Due string }
		} `json:"service_response"`
	}
	if json.Unmarshal(content, &answer) != nil || answer.Response[id].Items == nil {
		return nil, fmt.Errorf("%s has no reminders in its answer", id)
	}
	var reminders []entry
	for _, i := range answer.Response[id].Items {
		due, timed, known := parse(i.Due)
		text := short(i.Summary)
		if text == "" || !known || !due.Before(today.AddDate(0, 0, 1)) {
			continue
		}
		if due.Before(today) {
			text += " (Overdue)"
		} else if timed {
			text = clock(due) + " " + text
		}
		reminders = append(reminders, entry{due, text})
	}
	return reminders, nil
}

// parse reads a date, or a date and time, which is local when it has no offset.
func parse(text string) (at time.Time, timed, known bool) {
	if at, err := time.ParseInLocation(time.DateOnly, text, time.Local); err == nil {
		return at, false, true
	}
	if at, err := time.Parse(time.RFC3339, text); err == nil {
		return at.Local(), true, true
	}
	at, err := time.ParseInLocation("2006-01-02T15:04:05", text, time.Local)
	return at, true, err == nil
}

func clock(t time.Time) string { return t.Format("3:04 pm") }

// short is text on one line, cut when it is long.
func short(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	if letters := []rune(text); len(letters) > maxRunes {
		return strings.TrimSpace(string(letters[:maxRunes-1])) + "…"
	}
	return text
}

// concise is the first few entries, each once, and how many more there are.
func concise(entries []entry) []string {
	slices.SortFunc(entries, func(x, y entry) int {
		return cmp.Or(x.at.Compare(y.at), cmp.Compare(strings.ToLower(x.text), strings.ToLower(y.text)), cmp.Compare(x.text, y.text))
	})
	var texts []string
	for _, e := range entries {
		if !slices.ContainsFunc(texts, func(text string) bool { return strings.EqualFold(text, e.text) }) {
			texts = append(texts, e.text)
		}
	}
	if more := len(texts) - maxShown; more > 0 {
		texts = append(texts[:maxShown], fmt.Sprintf("+%d more", more))
	}
	return texts
}
