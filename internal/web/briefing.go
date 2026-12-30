package web

import (
	"context"
	"log"
	"net/http"
	"slices"
	"time"

	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
)

// oldChoices are what only Hacker News's page took when it was at /, so that an address with any still leads to it.
var oldChoices = []string{"at", "day", "from", "sort", "top", "unread", "view"}

type shownBriefing struct {
	At     time.Time
	Points []shownPoint
}

type shownPoint struct {
	story
	Text string
}

// home is the Daily Briefing: what the day holds, the stories most worth reading, and the first of what is in progress
// and in Queue. It only reads what is stored, and leaves out each part that has nothing.
func (s *server) home(w http.ResponseWriter, r *http.Request) {
	query, ctx := r.URL.Query(), r.Context()
	if slices.ContainsFunc(oldChoices, query.Has) {
		http.Redirect(w, r, "/hn?"+query.Encode(), http.StatusSeeOther)
		return
	}
	v := view{Source: "briefing", Unread: query.Get("hide") == "read"}
	look, done := s.chooseLook(w, r, v, "view")
	if done {
		return
	}
	today := store.Midnight(time.Now())
	places, err := s.places(r, v, "News", today)
	if err != nil {
		fail(w, err)
		return
	}
	shown, err := s.briefing(ctx, today.AddDate(0, 0, -1))
	if err != nil {
		fail(w, err)
		return
	}
	rows, err := s.underway(ctx, v)
	if err != nil {
		fail(w, err)
		return
	}
	hidden := false // Whether Hide Read left out all there was.
	if shown != nil && v.Unread {
		shown.Points = slices.DeleteFunc(shown.Points, func(p shownPoint) bool { return p.Seen() })
		if hidden = len(shown.Points) == 0; hidden {
			shown = nil
		}
	}
	day := s.day(ctx)
	s.render(w, "home.gohtml", map[string]any{
		"Briefing": shown,
		"CaughtUp": hidden,
		"Date":     today.Format("Monday, 2 January"),
		"Day":      day,
		"Look":     look,
		"Nothing":  day == nil && shown == nil && len(rows) == 0,
		"Places":   places,
		"Rows":     rows,
		"Status":   s.relevant(v, s.registry.Reports()),
		"Title":    v.title(),
		"View":     v,
	})
}

// underway are rows of what is being read, heard and watched, then of the rest of Queue, each with a heading that leads
// to all of it.
func (s *server) underway(ctx context.Context, v view) ([]group, error) {
	var groups []group
	shown := map[int64]bool{}
	add := func(label string, to view, items []store.Item) {
		for _, i := range items {
			shown[i.ID] = i.ID != 0
		}
		groups = append(groups, group{day: label, URL: v.toward(to).address(), Row: true, Cards: cards(items[:min(rowOfTiles, len(items))], 1)})
	}
	queued, _, err := s.queued(ctx, "")
	if err != nil {
		return nil, err
	}
	var books []store.Item // Queue has every one being read, once BookOrbit is set up.
	for _, i := range queued {
		if i.Source == "book" && i.BookStatus != store.WantToRead {
			books = append(books, i)
		}
	}
	add("Continue Reading", view{Source: "book"}, books)
	episodes, err := s.store.InProgress(ctx)
	if err != nil {
		return nil, err
	}
	add("Continue Listening", view{Source: "inprogress"}, episodes)
	shows, err := s.store.StremioGroup(ctx, store.StremioContinue)
	if err != nil {
		return nil, err
	}
	add("Continue Watching", view{Source: "stremio", Sub: store.StremioContinue}, shows)
	// Opening what is in progress doesn't finish it, so Hide Read is only for the rest.
	add("Queue", view{Source: "queue"}, v.hide(slices.DeleteFunc(queued, func(i store.Item) bool { return shown[i.ID] })))
	groups, _ = page(groups, 0)
	lists, err := s.lists(ctx)
	if err != nil {
		return nil, err
	}
	return groups, s.file(ctx, groups, lists, store.NoList, false)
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

// briefing is the last one made, or nil when it is off, from before a time or has no points.
func (s *server) briefing(ctx context.Context, since time.Time) (*shownBriefing, error) {
	assistant, ok := integration.Find[integration.Assistant](s.registry, integration.AI)
	if !ok {
		return nil, nil
	}
	preferences, err := s.store.Preferences(ctx)
	if err != nil || !preferences.Briefing {
		return nil, err
	}
	b, err := assistant.Briefing(ctx)
	if err != nil || b.At.Before(since) || len(b.Points) == 0 {
		return nil, err
	}
	shown := &shownBriefing{At: b.At}
	for _, p := range b.Points {
		i, err := s.store.Item(ctx, p.ID)
		if err != nil {
			return nil, err
		}
		shown.Points = append(shown.Points, shownPoint{story{i}, p.Text})
	}
	return shown, nil
}
