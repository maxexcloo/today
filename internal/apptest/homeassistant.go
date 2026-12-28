package apptest

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/config"
	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
)

// HomeToken is the made-up Home Assistant's token.
const HomeToken = "hidden-home-assistant"

// HomeAssistant answers as the service does, and only with its token.
type HomeAssistant struct {
	sync.Mutex
	Answers map[string]string // What each entity answers, as JSON: a state, a calendar's events or a list's items.
	Broken  []string          // Entities that fail, quoting the token.
	Refuses bool              // Whether it no longer takes the token.
	Asked   []string          // The addresses, with what was sent to them.
}

// ServeHTTP answers as the service does.
func (h *HomeAssistant) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.Lock()
	defer h.Unlock()
	body, _ := io.ReadAll(r.Body)
	h.Asked = append(h.Asked, strings.TrimSpace(r.Method+" "+r.URL.RequestURI()+" "+string(body)))
	if h.Refuses || r.Header.Get("Authorization") != "Bearer "+HomeToken {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	id := ""
	if state, ok := strings.CutPrefix(r.URL.Path, "/api/states/"); ok && r.Method == http.MethodGet {
		id = state
	} else if calendar, ok := strings.CutPrefix(r.URL.Path, "/api/calendars/"); ok && r.Method == http.MethodGet {
		id = calendar
	} else if r.URL.RequestURI() == "/api/services/todo/get_items?return_response=true" && r.Method == http.MethodPost {
		var sent struct {
			ID string `json:"entity_id"`
		}
		json.Unmarshal(body, &sent)
		id = sent.ID
	}
	answer, ok := h.Answers[id]
	switch {
	case slices.Contains(h.Broken, id):
		http.Error(w, "refused "+HomeToken, http.StatusBadGateway)
	case !ok:
		http.NotFound(w, r)
	case strings.HasPrefix(id, "todo."):
		io.WriteString(w, `{"changed_states":[],"service_response":{"`+id+`":{"items":`+answer+`}}}`)
	default:
		io.WriteString(w, answer)
	}
}

// Said are the addresses and bodies asked for since this was last called.
func (h *HomeAssistant) Said() []string {
	h.Lock()
	defer h.Unlock()
	asked := h.Asked
	h.Asked = nil
	return asked
}

// WithHome has an entity of each kind chosen in Home Assistant, which wasn't read yet.
func WithHome(t *testing.T) (*Test, *HomeAssistant) {
	today := time.Now().Format(time.DateOnly)
	at := store.Midnight(time.Now()).Add(10 * time.Hour).Format(time.RFC3339)
	h := &HomeAssistant{Answers: map[string]string{
		"weather.home":      `{"state":"partlycloudy","attributes":{"temperature":23.4,"temperature_unit":"°C"}}`,
		"calendar.personal": `[{"summary":"Dentist","start":{"dateTime":"` + at + `"},"end":{"dateTime":"` + at + `"}}]`,
		"todo.reminders":    `[{"summary":"Water Plants","due":"` + today + `"}]`,
	}}
	server := httptest.NewServer(h)
	t.Cleanup(server.Close)
	l := New(t)
	l.Config.HomeAssistant = config.Service{Key: HomeToken, URL: server.URL}
	l.Build()
	l.Choose("weather.home", []string{"calendar.personal"}, []string{"todo.reminders"})
	return l, h
}

// Choose sets the entities to read.
func (t *Test) Choose(weather string, calendars, todos []string) {
	t.Helper()
	p, err := t.Store.Preferences(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	p.WeatherEntity, p.CalendarEntities, p.TodoEntities = weather, calendars, todos
	if err := t.Store.SavePreferences(t.Context(), p); err != nil {
		t.Fatal(err)
	}
}

// Home reads Home Assistant, and gives the day and what the update said went wrong.
func (t *Test) Home(wantError bool) (integration.DaySummary, string) {
	t.Helper()
	failed := t.App.HomeAssistant.Update(t.Context())
	if (failed != nil) != wantError {
		t.Fatalf("got %v", failed)
	}
	if failed != nil && strings.Contains(failed.Error(), HomeToken) {
		t.Errorf("the token is in %v", failed)
	}
	day, err := t.App.HomeAssistant.Day(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return day, integration.Explain(failed)
}
