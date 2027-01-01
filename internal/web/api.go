package web

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
)

// The JSON API only reads: no GET changes anything or counts a visit. All of it but a thread, which is asked for live in
// reading.go, is what is stored, and so is all of MCP.

// How many items an answer has when a request doesn't say, and at most.
const (
	usualTop, mostTop       = 10, 50
	usualQueued, mostQueued = 50, 100
	usualSaved, mostSaved   = 50, 100
	usualFound, mostFound   = 25, 100
)

// badRequest is a mistake in what a request asks for, in words that can be shown.
type badRequest string

func (e badRequest) Error() string { return string(e) }

// answer gives what a request asks for as JSON, or an error as {"error": "..."}.
func answer(find func(*http.Request) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		code := http.StatusOK
		var found any
		var err error
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			code, found = http.StatusMethodNotAllowed, failure{"Method not allowed"}
		} else if found, err = find(r); err != nil {
			code, found = explain(err)
		}
		body, err := json.Marshal(found)
		if err != nil {
			code, found = explain(err)
			body, _ = json.Marshal(found)
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(code)
		w.Write(body)
	}
}

type failure struct {
	Error string `json:"error"`
}

// explain is an error's status and what to say of it. Only the log has an unexpected one's own words.
func explain(err error) (int, failure) {
	var bad badRequest
	switch {
	case errors.As(err, &bad):
		return http.StatusBadRequest, failure{bad.Error()}
	case errors.Is(err, sql.ErrNoRows):
		return http.StatusNotFound, failure{"Not found"}
	case errors.Is(err, errComments):
		log.Print(err)
		return http.StatusBadGateway, failure{"The comments didn't load. Try again shortly."}
	}
	log.Print(err)
	return http.StatusInternalServerError, failure{"Something went wrong. Try again shortly."}
}

// limit is how many items a request asks for.
func limit(r *http.Request, usual, most int) (int, error) {
	query := r.URL.Query()
	if !query.Has("limit") {
		return usual, nil
	}
	n, err := strconv.Atoi(query.Get("limit"))
	if err != nil {
		n = 0
	}
	return n, within(n, most)
}

// within refuses a limit that is out of range.
func within(limit, most int) error {
	if limit < 1 || limit > most {
		return badRequest(fmt.Sprintf("limit must be a whole number from 1 to %d", most))
	}
	return nil
}

// stamp is a time in UTC to the second, or nil when it isn't known.
func stamp(t time.Time) *time.Time {
	if t.Unix() <= 0 {
		return nil
	}
	t = t.UTC().Truncate(time.Second)
	return &t
}

// link is what every item has.
type link struct {
	ID            *int64 `json:"id"` // Null for a list's entry that isn't an item here.
	Title         string `json:"title"`
	URL           string `json:"url"`
	DiscussionURL string `json:"discussion_url"`
	Source        string `json:"source"`
	Section       string `json:"section"`
}

func linkTo(i store.Item) link {
	l := link{Title: story{i}.Headline(), URL: i.URL, DiscussionURL: i.DiscussionURL, Source: story{i}.Kind(), Section: i.Section}
	if i.ID != 0 {
		l.ID = &i.ID
	}
	return l
}

type entry struct {
	link
	Points   int        `json:"points"`
	Comments int        `json:"comments"`
	At       *time.Time `json:"at"`
	Duration int        `json:"duration"` // An episode's or a video's, or that of what is in progress in Stremio, in seconds, or 0.
}

// entries are the first items, up to a limit.
func entries(items []store.Item, limit int) []entry {
	shown := []entry{}
	for _, i := range items[:min(limit, len(items))] {
		shown = append(shown, entry{linkTo(i), i.Points, i.Comments, stamp(i.At), i.Length})
	}
	return shown
}

type briefingPoint struct {
	link
	Text string `json:"text"`
}

type briefingAnswer struct {
	At     *time.Time      `json:"at"`
	Points []briefingPoint `json:"points"`
}

type unreadCounts struct {
	Total    int            `json:"total"`
	BySource map[string]int `json:"by_source"`
}

type queueCounts struct {
	Total   int  `json:"total"`
	YouTube int  `json:"youtube"`
	Podcast int  `json:"podcast"`
	Stremio int  `json:"stremio"`
	Book    *int `json:"book,omitempty"` // Left out until BookOrbit is set up.
}

type counts struct {
	Unread unreadCounts `json:"unread"`
	Saved  int          `json:"saved"`
	Queue  queueCounts  `json:"queue"`
}

type statusAnswer struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Updated   *time.Time `json:"updated"`
	Failed    bool       `json:"failed"`
	LastError string     `json:"last_error"`
}

func (s *server) briefingJSON(r *http.Request) (any, error) {
	n, err := limit(r, usualTop, mostTop)
	if err != nil {
		return nil, err
	}
	return s.overview(r.Context(), n)
}

// overview is a whole screen in one answer: the briefing, what the day holds, the best unread items of today and yesterday,
// counts as in the sidebar, and how syncs are going.
func (s *server) overview(ctx context.Context, limit int) (any, error) {
	now := time.Now()
	shown := struct {
		GeneratedAt *time.Time              `json:"generated_at"`
		Briefing    *briefingAnswer         `json:"briefing"`
		Day         *integration.DaySummary `json:"day,omitempty"`
		Top         []entry                 `json:"top"`
		Counts      counts                  `json:"counts"`
		Status      []statusAnswer          `json:"status"`
	}{GeneratedAt: stamp(now), Day: s.day(ctx), Status: []statusAnswer{}}

	b, err := s.briefing(ctx, now.Add(-24*time.Hour))
	if err != nil {
		return nil, err
	}
	if b != nil {
		shown.Briefing = &briefingAnswer{At: stamp(b.At)}
		for _, p := range b.Points {
			shown.Briefing.Points = append(shown.Briefing.Points, briefingPoint{linkTo(p.Item), p.Text})
		}
	}

	items, sources, err := s.best(ctx, now)
	if err != nil {
		return nil, err
	}
	unread := unreadCounts{Total: len(items), BySource: map[string]int{}}
	for _, source := range sources {
		unread.BySource[source] = 0
	}
	for _, i := range items {
		unread.BySource[i.Source]++
	}
	shown.Top, shown.Counts.Unread = entries(items, limit), unread

	if s.registry.Has(integration.Karakeep) {
		saved, err := s.store.Saved(ctx)
		if err != nil {
			return nil, err
		}
		shown.Counts.Saved = len(saved)
	}
	if _, shown.Counts.Queue, err = s.queued(ctx, ""); err != nil {
		return nil, err
	}

	for _, each := range s.services(ctx, "") {
		// One whose sign-in the service ended is no longer connected, which its failure says.
		if each.Configured && (each.Connected || each.Failed) {
			shown.Status = append(shown.Status, statusAnswer{each.ID(), each.Name(), stamp(each.Updated), each.Failed, each.LastError})
		}
	}
	return shown, nil
}

// best are the unread items of today and yesterday, the best first, and the sources they can be from.
func (s *server) best(ctx context.Context, now time.Time) (items []store.Item, sources []string, err error) {
	for _, each := range s.registry.All() {
		if m := each.Meta(); hasPage(m) {
			sources = append(sources, m.Source)
		}
	}
	today := store.Midnight(now)
	if items, err = s.store.Unread(ctx, sources, today.AddDate(0, 0, -1), today.AddDate(0, 0, 1)); err != nil {
		return nil, nil, err
	}
	preferences, err := s.store.Preferences(ctx)
	if err != nil {
		return nil, nil, err
	}
	ranked := preferences.Ranking && s.registry.Has(integration.AI)
	slices.SortStableFunc(items, func(x, y store.Item) int { // They come with the newest first.
		if ranked && x.Score != y.Score {
			return cmp.Compare(y.Score, x.Score)
		}
		return cmp.Compare(y.Points, x.Points)
	})
	return items, sources, nil
}

// queued is what Queue holds of one service, or of every one for "", the newest first as on its page, and how many each has.
func (s *server) queued(ctx context.Context, only string) (items []store.Item, n queueCounts, err error) {
	for _, each := range s.queueServices() {
		kept, err := each.items(s, ctx)
		if err != nil {
			return nil, n, err
		}
		held := len(kept)
		switch each.Name {
		case integration.BookOrbit:
			n.Book = &held
		case integration.PocketCasts:
			n.Podcast = held
		case integration.Stremio:
			n.Stremio = held
		case integration.YouTube:
			n.YouTube = held
		}
		n.Total += len(kept)
		if only == "" || only == each.Name {
			items = append(items, kept...)
		}
	}
	if only == "" {
		store.Newest(items)
	}
	return items, n, nil
}

func (s *server) queueJSON(r *http.Request) (any, error) {
	n, err := limit(r, usualQueued, mostQueued)
	if err != nil {
		return nil, err
	}
	return s.queueAnswer(r.Context(), r.URL.Query().Get("service"), n)
}

// queueNames are the services that Queue can be asked for.
func (s *server) queueNames() []string {
	names := []string{integration.YouTube, integration.PocketCasts}
	if s.registry.Has(integration.BookOrbit) {
		names = append(names, integration.BookOrbit)
	}
	return append(names, integration.Stremio)
}

// queueAnswer is what Queue holds of one service, or of every one for "".
func (s *server) queueAnswer(ctx context.Context, service string, limit int) (any, error) {
	if names := s.queueNames(); service != "" && !slices.Contains(names, service) {
		last := len(names) - 1
		return nil, badRequest("service must be " + strings.Join(names[:last], ", ") + " or " + names[last])
	}
	items, counted, err := s.queued(ctx, service)
	return struct {
		Counts queueCounts `json:"counts"`
		Items  []entry     `json:"items"`
	}{counted, entries(items, limit)}, err
}

type listAnswer struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
	Count int    `json:"count"`
}

func (s *server) savedJSON(r *http.Request) (any, error) {
	n, err := limit(r, usualSaved, mostSaved)
	if err != nil {
		return nil, err
	}
	return s.savedAnswer(r.Context(), r.URL.Query().Get("list"), n)
}

// savedAnswer is everything saved for "", or one of Karakeep's lists with those nested in it.
func (s *server) savedAnswer(ctx context.Context, id string, limit int) (any, error) {
	if !s.registry.Has(integration.Karakeep) {
		return nil, sql.ErrNoRows
	}
	lists, err := s.lists(ctx)
	if err != nil {
		return nil, err
	}
	top := []listAnswer{}
	var chosen *store.List
	for _, l := range lists {
		if l.Service != integration.Karakeep {
			continue
		}
		if len(l.Above) == 1 {
			top = append(top, listAnswer{l.ID, l.Title, l.Count})
		}
		if itoa(l.ID) == id {
			chosen = &l
		}
	}
	var items []store.Item
	switch {
	case id == "":
		items, err = s.store.Saved(ctx)
	case chosen != nil:
		items, err = s.store.Contents(ctx, *chosen)
	default:
		err = sql.ErrNoRows
	}
	return struct {
		Lists []listAnswer `json:"lists"`
		Items []entry      `json:"items"`
	}{top, entries(items, limit)}, err
}

func (s *server) searchJSON(r *http.Request) (any, error) {
	n, err := limit(r, usualFound, mostFound)
	if err != nil {
		return nil, err
	}
	return s.searchAnswer(r.Context(), r.URL.Query().Get("q"), r.URL.Query().Get("in"), n)
}

// searchAnswer searches what is held here, as the search page does. All of Hacker News isn't a scope of it.
func (s *server) searchAnswer(ctx context.Context, typed, in string, limit int) (any, error) {
	q, words := typedQuery(typed)
	if len(words) == 0 {
		return nil, badRequest("q must have something to search for")
	}
	lists, err := s.lists(ctx)
	if err != nil {
		return nil, err
	}
	found, filed, err := s.search(ctx, words, lists)
	if err != nil {
		return nil, err
	}
	scopes := s.scopes(lists, filed)
	chosen := slices.IndexFunc(scopes, func(each searchScope) bool { return each.name == in })
	if chosen < 0 {
		return nil, sql.ErrNoRows
	}
	found = slices.DeleteFunc(found, func(i store.Item) bool { return !scopes[chosen].holds(i) })
	if found, err = s.store.Whole(ctx, found[:min(limit, len(found))]); err != nil {
		return nil, err
	}
	return struct {
		Query string  `json:"query"`
		Items []entry `json:"items"`
	}{q, entries(found, limit)}, nil
}
