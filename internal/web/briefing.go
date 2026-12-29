package web

import (
	"context"
	"log"
	"net/http"
	"time"

	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
)

type shownBriefing struct {
	At     time.Time
	Day    *integration.DaySummary // Nil when there is nothing in it.
	Folded bool
	Points []shownPoint
}

type shownPoint struct {
	story
	Text string
}

// showBriefing is the briefing for a page, or nil when it has none. It heads only the current day,
// whole, on Hacker News and Reddit. One older than the two days shown there is left out.
func (s *server) showBriefing(r *http.Request, v view, last time.Time) (*shownBriefing, error) {
	today := store.Midnight(time.Now())
	if !v.Scored() || v.Period != "" || v.Sub != "" || !last.Equal(today) || r.URL.Query().Get("from") != "" {
		return nil, nil
	}
	shown, err := s.briefing(r.Context(), today.AddDate(0, 0, -1), v.Unread)
	if err != nil {
		return nil, err
	}
	day := s.day(r.Context())
	if shown == nil && day != nil {
		shown = &shownBriefing{At: day.At}
	}
	if shown != nil {
		shown.Day, shown.Folded = day, folded(r, "briefing")
	}
	return shown, nil
}

// day is what the reader's day holds, or nil when that isn't known or is nothing. A failure is only logged, as
// everything else can do without it.
func (s *server) day(ctx context.Context) *integration.DaySummary {
	home, ok := integration.Find[integration.DayContext](s.registry, integration.HomeAssistant)
	if !ok {
		return nil
	}
	day, err := home.Day(ctx)
	if err != nil {
		log.Printf("Day: %v", err)
		return nil
	}
	if day.Empty() {
		return nil
	}
	return &day
}

// briefing is the last one made, or nil when it is off, from before a time or has no points to show.
func (s *server) briefing(ctx context.Context, since time.Time, unread bool) (*shownBriefing, error) {
	assistant, ok := integration.Find[integration.Assistant](s.registry, integration.AI)
	if !ok {
		return nil, nil
	}
	preferences, err := s.store.Preferences(ctx)
	if err != nil || !preferences.Briefing {
		return nil, err
	}
	b, err := assistant.Briefing(ctx)
	if err != nil || b.At.Before(since) {
		return nil, err
	}
	shown := &shownBriefing{At: b.At}
	for _, p := range b.Points {
		i, err := s.store.Item(ctx, p.ID)
		if err != nil {
			return nil, err
		}
		if !unread || !i.Seen() {
			shown.Points = append(shown.Points, shownPoint{story{i}, p.Text})
		}
	}
	if len(shown.Points) == 0 {
		return nil, nil
	}
	return shown, nil
}
