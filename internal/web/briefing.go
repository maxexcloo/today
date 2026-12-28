package web

import (
	"net/http"
	"time"

	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
)

type shownBriefing struct {
	At     time.Time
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
	assistant, ok := integration.Find[integration.Assistant](s.registry, integration.AI)
	if !ok || !v.Scored() || v.Period != "" || v.Sub != "" || !last.Equal(today) || r.URL.Query().Get("from") != "" {
		return nil, nil
	}
	preferences, err := s.store.Preferences(r.Context())
	if err != nil || !preferences.Briefing {
		return nil, err
	}
	b, err := assistant.Briefing(r.Context())
	if err != nil || b.At.Before(today.AddDate(0, 0, -1)) {
		return nil, err
	}
	shown := &shownBriefing{At: b.At, Folded: folded(r, "briefing")}
	for _, p := range b.Points {
		i, err := s.store.Item(r.Context(), p.ID)
		if err != nil {
			return nil, err
		}
		if !v.Unread || !i.Read {
			shown.Points = append(shown.Points, shownPoint{story{i}, p.Text})
		}
	}
	if len(shown.Points) == 0 {
		return nil, nil
	}
	return shown, nil
}
