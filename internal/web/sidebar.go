package web

import (
	"cmp"
	"context"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
)

type option struct {
	Label, URL string
	Current    bool
}

// place is a link with how many stories wait or are kept there. Reddit's holds its subreddits, YouTube's its
// channels, Pocket Casts' its shows, BookOrbit's its libraries, Stremio's its groups, a service's in Queue its
// playlists, and Karakeep's in Saved its lists.
type place struct {
	option
	Path   string // A list's full path, for its tooltip.
	Count  int
	Source string // The icon it has, or "" for none.
	Kind   string // What it holds, in the plural.
	Places []place
	Fold   string // The cookie remembering whether those are folded away.
	Folded bool
}

// sideSection is a section of the sidebar with its sources.
type sideSection struct {
	Label  string
	Places []place
}

// hasPage is whether an integration's items have a page. YouTube's also holds videos from feeds, so it is
// there without being set up.
func hasPage(m integration.Meta) bool {
	return m.Source != "" && (m.Configured || m.ID == integration.YouTube)
}

// places are the sidebar's sections, or only the named one, with unread counts for the two days up to last,
// or of every book.
func (s *server) places(r *http.Request, v view, only string, last time.Time) ([]sideSection, error) {
	tallies, err := s.store.Tallies(r.Context(), last.AddDate(0, 0, -1), last.AddDate(0, 0, 1), v.Period)
	if err != nil {
		return nil, err
	}
	unread := map[string]int{}
	for _, t := range tallies {
		unread[t.Source] += t.Unread
	}
	affinity, err := s.affinity(r)
	if err != nil {
		return nil, err
	}
	var sections []sideSection
	for _, each := range s.registry.All() {
		m := each.Meta()
		if !hasPage(m) || only != "" && m.Section != only {
			continue
		}
		p := place{option: option{m.Label, v.With("source", m.Source), m.Source == v.Source && v.Sub == ""}, Count: unread[m.Source], Source: m.Source}
		if m.Follows != "" {
			p.Kind, p.Fold, p.Folded = m.Follows, m.Source, folded(r, m.Source)
			if p.Places, err = s.followed(r.Context(), v, m.Source, tallies, affinity); err != nil {
				return nil, err
			}
		} else if m.Source == "stremio" {
			p.Kind, p.Fold, p.Folded = "Groups", m.Source, folded(r, m.Source)
			if p.Places, err = s.tvPlaces(r.Context(), v); err != nil {
				return nil, err
			}
		}
		if n := len(sections); n == 0 || sections[n-1].Label != m.Section {
			sections = append(sections, sideSection{Label: m.Section})
			if m.Section == "News" {
				sections[n].Places = []place{{option: option{"Daily Briefing", v.With("source", "briefing"), v.Source == "briefing"}, Source: "briefing"}}
			}
		}
		under := &sections[len(sections)-1]
		under.Places = append(under.Places, p)
	}
	return sections, nil
}

// affinity is how much the reader likes what they follow, or nothing for A to Z, which is the order of those liked the
// same.
func (s *server) affinity(r *http.Request) (map[string]int, error) {
	preferences, err := s.store.Preferences(r.Context())
	if err != nil {
		return nil, err
	}
	order := chosen(r, "follows")
	if order != "liked" && order != "title" {
		order = preferences.FollowsOrder
	}
	if order != "liked" {
		return nil, nil
	}
	return s.store.Affinity(r.Context())
}

// followed are links to a source's subreddits, channels, shows or libraries, and to the one shown if it isn't among
// them, with the most liked first.
func (s *server) followed(ctx context.Context, v view, source string, tallies []store.Tally, affinity map[string]int) ([]place, error) {
	follows, err := s.store.Follows(ctx, source)
	if err != nil {
		return nil, err
	}
	none, waiting := len(follows) == 0, map[string]int{}
	for _, t := range tallies {
		if t.Source == source {
			waiting[strings.ToLower(t.Origin)] = t.Unread
			if none && source == "reddit" { // Redlib hasn't been read yet.
				follows = append(follows, store.Follow{ID: t.Origin, Title: "r/" + t.Origin})
			}
		}
	}
	current := func(f store.Follow) bool { return source == v.Source && strings.EqualFold(f.ID, v.Sub) }
	if source == v.Source && v.Sub != "" && !slices.ContainsFunc(follows, current) {
		follows = append(follows, store.Follow{ID: v.Sub, Title: cmp.Or(v.Name, "r/"+v.Sub)})
	}
	liked := func(f store.Follow) int { return affinity[strings.ToLower(store.VisitName(source, f.ID))] }
	slices.SortStableFunc(follows, func(x, y store.Follow) int {
		return cmp.Or(cmp.Compare(liked(y), liked(x)), cmp.Compare(strings.ToLower(x.Title), strings.ToLower(y.Title)), cmp.Compare(x.ID, y.ID))
	})
	var places []place
	for _, f := range follows {
		places = append(places, place{option: option{f.Title, v.With(source, f.ID), current(f)}, Count: waiting[strings.ToLower(f.ID)]})
	}
	return places, nil
}

// listPlaces are links to a service's lists, in the view's order, except nested ones, which their
// parents' pages cover.
func listPlaces(lists []store.List, service string, v view) []place {
	var places []place
	for _, l := range lists {
		if l.Service == service && len(l.Above) == 1 {
			places = append(places, place{option: option{l.Name(), v.toward(view{List: &l}).address(), v.List != nil && v.List.ID == l.ID}, Count: l.Count, Path: l.Name()})
		}
	}
	return places
}

// everySaved are the parts of Saved, in its sidebar's order: from A to Z.
var everySaved = []struct{ label, name string }{
	{"Feeds", "feed"}, {"Hacker News", "hn"}, {"Karakeep", "karakeep"}, {"Pocket Casts", "podcast"}, {"Reddit", "reddit"},
}

func savedLabel(name string) string {
	if name == "unsorted" { // Which is under Karakeep, with its lists.
		return "Unsorted"
	}
	for _, each := range everySaved {
		if each.name == name {
			return each.label
		}
	}
	return "Saved"
}

// savedPlaces is Saved's sidebar: everything, then each of its parts with something in it, or that is shown, and
// Karakeep always, with what is in none of its lists and then those under it. It also gives what is in the view's part,
// or everything, for the page.
func (s *server) savedPlaces(r *http.Request, v view, lists []store.List) ([]sideSection, []store.Item, error) {
	saved, err := s.store.Saved(r.Context())
	if err != nil {
		return nil, nil, err
	}
	at := func(label, name string) option {
		return option{label, v.toward(view{Source: "saved", Kept: name}).address(), v.Source == "saved" && v.Kept == name}
	}
	places := []place{{option: at("All", ""), Count: len(saved), Source: "save"}}
	for _, each := range everySaved {
		p := place{option: at(each.label, each.name), Source: each.name}
		for _, i := range saved {
			if (view{Kept: each.name}).keeps(i) {
				p.Count++
			}
		}
		if each.name == "karakeep" {
			unsorted := place{option: at("Unsorted", "unsorted")}
			for _, i := range saved {
				if i.Unsorted {
					unsorted.Count++
				}
			}
			// The page of one of these shows where it is.
			p.Kind, p.Fold, p.Folded = "Lists", "saved", v.List == nil && !unsorted.Current && folded(r, "saved")
			if unsorted.Count > 0 || unsorted.Current {
				p.Places = append(p.Places, unsorted)
			}
			p.Places = append(p.Places, listPlaces(lists, "karakeep", v)...)
		} else if p.Count == 0 && !p.Current {
			continue
		}
		places = append(places, p)
	}
	held := slices.DeleteFunc(saved, func(i store.Item) bool { return !v.keeps(i) })
	return []sideSection{{Label: "Saved", Places: places}}, held, nil
}

// queueService is a service whose videos, episodes, books, shows or films Queue holds.
type queueService struct {
	Label, Name string
	Kind        string // What its places are, in the plural, or "" when it has none.
	optional    bool   // Whether it is left out until it is set up.
	items       func(*server, context.Context) ([]store.Item, error)
	places      func(*server, context.Context, view, []store.List) ([]place, error)
}

// everyQueue are the sections Queue's sidebar can have, in its order: from A to Z.
var everyQueue = []queueService{
	{"BookOrbit", integration.BookOrbit, "", true, (*server).reading, nil},
	{"Pocket Casts", "podcast", "Playlists", false, (*server).listening, (*server).podcastPlaces},
	{"Stremio", integration.Stremio, "", false, (*server).watchlist, nil},
	{"YouTube", "youtube", "Playlists", false, (*server).watching, (*server).playlistPlaces},
}

// queueServices are the sections it has.
func (s *server) queueServices() []queueService {
	return slices.DeleteFunc(slices.Clone(everyQueue), func(q queueService) bool { return q.optional && !s.registry.Has(q.Name) })
}

func queueLabel(name string) string {
	for _, q := range everyQueue {
		if q.Name == name {
			return q.Label
		}
	}
	return "Queue"
}

func (s *server) reading(ctx context.Context) ([]store.Item, error) { return s.store.Reading(ctx) }

func (s *server) watchlist(ctx context.Context) ([]store.Item, error) { return s.store.Watchlist(ctx) }

func (s *server) watching(ctx context.Context) ([]store.Item, error) {
	return s.store.Watching(ctx, s.registry.Connected(ctx, integration.YouTube))
}

func (s *server) listening(ctx context.Context) ([]store.Item, error) {
	return s.store.Listening(ctx, s.registry.Connected(ctx, integration.PocketCasts))
}

// queuePlaces is Queue's sidebar: everything, then each service with its own places under it. It also gives what is in
// the view's service, or in every one, for the page.
func (s *server) queuePlaces(r *http.Request, v view, lists []store.List) (sections []sideSection, held []store.Item, err error) {
	at := func(service string) option {
		return option{queueLabel(service), v.toward(view{Source: "queue", Queued: service}).address(), v.Source == "queue" && v.Queued == service}
	}
	everything := place{option: at(""), Source: "queue"}
	everything.Label = "All"
	var services []place
	for _, q := range s.queueServices() {
		items, err := q.items(s, r.Context())
		if err != nil {
			return nil, nil, err
		}
		if v.Queued == "" || v.Queued == q.Name {
			held = append(held, items...)
		}
		p := place{option: at(q.Name), Count: len(items), Source: q.Name, Kind: q.Kind, Fold: "queue-" + q.Name}
		p.Folded = folded(r, p.Fold)
		if q.places != nil {
			if p.Places, err = q.places(s, r.Context(), v, lists); err != nil {
				return nil, nil, err
			}
		}
		everything.Count += p.Count
		services = append(services, p)
	}
	if v.Queued == "" {
		store.Newest(held)
	}
	return []sideSection{{Label: "Queue", Places: append([]place{everything}, services...)}}, held, nil
}

// playlistPlaces are the reader's playlists on YouTube or, until it is connected, what is queued here.
func (s *server) playlistPlaces(ctx context.Context, v view, lists []store.List) ([]place, error) {
	if s.registry.Connected(ctx, integration.YouTube) {
		return listPlaces(lists, "youtube", v), nil
	}
	own, err := s.store.OwnQueue(ctx)
	if err != nil {
		return nil, err
	}
	today := place{option: option{store.QueueTitle, v.toward(view{Source: "own"}).address(), v.Source == "own"}, Count: len(own)}
	return []place{today}, nil
}

// podcastPlaces are the reader's playlists in Pocket Casts, which has In Progress and Unplayed among them, or until it
// is connected, those two as they are here.
func (s *server) podcastPlaces(ctx context.Context, v view, lists []store.List) ([]place, error) {
	if s.registry.Connected(ctx, integration.PocketCasts) {
		return listPlaces(lists, "podcast", v), nil
	}
	var places []place
	for _, each := range []struct {
		label, source string
		items         func(context.Context) ([]store.Item, error)
	}{{"In Progress", "inprogress", s.store.InProgress}, {"Unplayed", "unplayed", s.store.Unplayed}} {
		items, err := each.items(ctx)
		if err != nil {
			return nil, err
		}
		places = append(places, place{option: option{each.label, v.toward(view{Source: each.source}).address(), v.Source == each.source}, Count: len(items)})
	}
	return places, nil
}

// visit counts opening a followed subreddit's, channel's, show's or library's page, unless it was reached from that
// same page, as by changing one of its choices, or shows more of it. A failure only leaves the visit out.
func (s *server) visit(r *http.Request, v view) {
	from := strings.TrimSuffix(cameFrom(r).EscapedPath(), "/")
	page := view{Source: v.Source, Sub: v.Sub}.address()
	same := func(end string) bool { return strings.EqualFold(from, page+end) }
	if v.Sub == "" || r.URL.Query().Has("after") || r.URL.Query().Has("from") || slices.ContainsFunc([]string{"", "/new", "/top"}, same) {
		return
	}
	followed, err := s.store.Follows(r.Context(), v.Source)
	if err == nil && slices.ContainsFunc(followed, func(f store.Follow) bool { return strings.EqualFold(f.ID, v.Sub) }) {
		err = s.store.Visit(r.Context(), store.VisitName(v.Source, v.Sub))
	}
	if err != nil {
		log.Printf("Visit: %v", err)
	}
}
