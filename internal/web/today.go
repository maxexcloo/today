package web

import (
	"cmp"
	"context"
	"database/sql"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
)

// longer are the periods beside each day's posts on Reddit.
var longer = []struct{ name, label, title string }{
	{"week", "Week", "This Week"}, {"month", "Month", "This Month"}, {"year", "Year", "This Year"}, {"all", "All Time", "All Time"},
}

// today shows the page a view names, with the rest of its choices from the address.
func (s *server) today(v view) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { s.show(w, r, v) }
}

func (s *server) show(w http.ResponseWriter, r *http.Request, v view) {
	query := r.URL.Query()
	preferences, err := s.store.Preferences(r.Context())
	if err != nil {
		fail(w, err)
		return
	}
	v.Ranked = preferences.Ranking && s.registry.Has(integration.AI)
	v.Sub, v.Top, v.Unread = r.PathValue("sub"), query.Get("top"), query.Get("unread") == "1"
	if r.URL.Path != "/" {
		v.Day = query.Get("day")
	}
	if v.Source == "reddit" {
		v.Period = query.Get("t")
	}
	if v.Sub == "" || v.Source != "reddit" { // A subreddit's is in its path.
		v.Sort = query.Get("sort")
	}
	if v.Sub != "" && v.Source == "stremio" {
		if v.Name = tvLabel(v.Sub); v.Name == "" {
			fail(w, sql.ErrNoRows)
			return
		}
	} else if v.Sub != "" && v.Source != "reddit" {
		if v.Name, err = s.store.OriginName(r.Context(), v.Source, v.Sub); err != nil {
			fail(w, err)
			return
		}
	}
	title := ""
	periods := []string{"Day", ""}
	for _, p := range longer {
		periods = append(periods, p.label, p.name)
		if p.name == v.Period {
			title = p.title
		}
	}
	if title == "" {
		v.Period = ""
	} else {
		v.Day = ""
	}
	last := store.Midnight(time.Now())
	if v.Day != "" {
		parsed, err := time.ParseInLocation(time.DateOnly, v.Day, time.Local)
		if err != nil {
			http.Error(w, "Choose a day such as 2026-01-31", http.StatusBadRequest)
			return
		}
		last = parsed
	}

	lists, err := s.lists(r.Context())
	if err != nil {
		fail(w, err)
		return
	}
	if id := query.Get("list"); r.URL.Path == "/playlist" && id != "" {
		own, err := s.store.Setting(r.Context(), "youtube-playlist")
		if err != nil {
			fail(w, err)
			return
		}
		if id == own {
			http.Redirect(w, r, view{Source: "own"}.address(), http.StatusSeeOther)
			return
		}
	}
	if v.Source == "list" {
		n := slices.IndexFunc(lists, func(l store.List) bool {
			if id := r.PathValue("id"); id != "" {
				return itoa(l.ID) == id
			}
			return l.Service == "youtube" && l.Remote != "" && l.Remote == query.Get("list")
		})
		if n < 0 {
			fail(w, sql.ErrNoRows)
			return
		}
		v.List = &lists[n]
		// A playlist made here has YouTube's address only once it is there.
		if r.PathValue("id") != "" && v.List.Service == "youtube" && v.List.Remote != "" {
			http.Redirect(w, r, v.address(), http.StatusSeeOther)
			return
		}
	}
	look, done := s.chooseLook(w, r, v)
	if done {
		return
	}
	if !slices.Contains(v.sorts(), v.Sort) {
		v.Sort = ""
	}
	if !slices.Contains(v.tops(), v.Top) {
		v.Top = ""
	}
	service := v.service()
	at := query.Get("at")
	if at == "" { // Otherwise the page it leads to counts.
		s.visit(r, v)
	}
	var places []sideSection
	var kept []store.Item // All of Queue's or Saved's, which their sidebars count.
	if v.inQueue() {
		places, kept, err = s.queuePlaces(r, v, lists)
	} else if service == "karakeep" {
		places, kept, err = s.savedPlaces(r, v, lists)
	} else {
		places, err = s.places(r, v, s.registry.Section(v.Source), last)
	}
	if err != nil {
		fail(w, err)
		return
	}
	var groups []group
	older := ""
	held, matched := false, false // Whether there is anything on these days, and anything the filter keeps, read or not.
	if v.List != nil {
		items, err := s.store.Contents(r.Context(), *v.List)
		if err != nil {
			fail(w, err)
			return
		}
		shown := cards(v.arrange(items), 1)
		for n := range shown {
			shown[n].Music = v.List.Service == "youtube" && strings.EqualFold(strings.TrimSpace(v.List.Title), store.MusicTitle)
		}
		groups = append(groups, group{Cards: shown})
	} else if v.Source == "queue" || v.Source == "saved" {
		if v.Kept == "hn" {
			if err := s.number(r.Context(), kept); err != nil {
				fail(w, err)
				return
			}
		}
		groups = append(groups, group{Cards: cards(v.arrange(kept), 1)})
	} else if v.Source == "own" {
		items, err := s.store.OwnQueue(r.Context())
		if err != nil {
			fail(w, err)
			return
		}
		groups = append(groups, group{Cards: cards(v.arrange(items), 1)})
	} else if v.Source == "inprogress" || v.Source == "unplayed" {
		read := map[string]func(context.Context) ([]store.Item, error){"inprogress": s.store.InProgress, "unplayed": s.store.Unplayed}
		items, err := read[v.Source](r.Context())
		if err != nil {
			fail(w, err)
			return
		}
		groups = append(groups, group{Cards: cards(v.arrange(items), 1)})
	} else if v.Source == "book" {
		items, err := s.store.Books(r.Context(), v.Sub)
		if err != nil {
			fail(w, err)
			return
		}
		groups, matched = v.shelves(items), len(items) > 0
	} else if v.Source == "stremio" {
		if groups, matched, err = s.tv(r.Context(), v, look.View() == "thumbnails"); err != nil {
			fail(w, err)
			return
		}
	} else {
		add := func(heading string, items []store.Item, err error) error {
			if err != nil {
				return err
			}
			likely, unlikely := v.choose(items)
			held, matched = held || len(items) > 0, matched || len(likely)+len(unlikely) > 0
			likely, unlikely = v.hide(likely), v.hide(unlikely)
			shown := []group{{day: heading, Cards: cards(likely, 1)}, {day: heading, Unlikely: true, Cards: cards(unlikely, len(likely)+1)}}
			if v.Source == "hn" {
				tiers := tiers(items)
				for _, g := range shown {
					for n := range g.Cards {
						g.Cards[n].Tier = tiers[g.Cards[n].ID]
					}
				}
			}
			groups = append(groups, shown...)
			return nil
		}
		if v.Period != "" {
			items, failed := s.store.InPeriod(r.Context(), v.Source, v.Sub, v.Period)
			err = add(title, items, failed)
		} else {
			for n := range 2 {
				start := last.AddDate(0, 0, -n)
				items, failed := s.store.Between(r.Context(), v.Source, v.Sub, start, start.AddDate(0, 0, 1))
				err = cmp.Or(err, add(v.heading(start), items, failed))
			}
			if err == nil { // Days without anything are skipped.
				var next time.Time
				var any bool
				if next, any, err = s.store.Before(r.Context(), v.Source, v.Sub, v.Unread, last.AddDate(0, 0, -1)); any {
					older = v.With("day", next.Format(time.DateOnly))
				}
			}
		}
		if err != nil {
			fail(w, err)
			return
		}
	}
	from, _ := strconv.Atoi(query.Get("from"))
	from = max(from, 0)
	if at != "" {
		// It leads to the page with a story, wherever that is by now, or else to the one asked for.
		query.Del("at")
		if n := position(groups, at); n >= 0 {
			query.Del("from")
			if first := n - n%pageSize; first > 0 {
				query.Set("from", strconv.Itoa(first))
			}
		}
		http.Redirect(w, r, (&url.URL{Path: r.URL.Path, RawQuery: query.Encode()}).String(), http.StatusSeeOther)
		return
	}
	groups, further := page(groups, from)
	shown := store.NoList
	if v.List != nil {
		shown = v.List.ID
	} else if v.Source == "own" {
		shown = store.QueueOwn
	}
	if err := s.file(r.Context(), groups, shown, service == "karakeep"); err != nil {
		fail(w, err)
		return
	}
	more := older
	if further {
		query.Set("from", strconv.Itoa(from+pageSize))
		more = "?" + query.Encode()
	}

	var refused []string
	for _, each := range []string{"youtube", "podcast"} {
		if each != service && (v.Source != "queue" || v.Queued != "") {
			continue
		}
		lines, err := s.store.Refused(r.Context(), each, max(shown, store.QueueOwn))
		if err != nil {
			fail(w, err)
			return
		}
		refused = append(refused, lines...)
	}
	briefing, err := s.showBriefing(r, v, last)
	if err != nil {
		fail(w, err)
		return
	}

	status := s.registry.Reports()
	connect := s.connect(r.Context(), v)
	var managed []store.List
	for _, l := range lists {
		if l.Service == service {
			managed = append(managed, l)
		}
	}
	slices.SortStableFunc(managed, func(x, y store.List) int { return cmp.Compare(strings.ToLower(x.Name()), strings.ToLower(y.Name())) })
	s.render(w, "today.gohtml", map[string]any{
		"Briefing": briefing,
		"Connect":  connect,
		"Empty":    s.empty(v, connect.Name != "", held, matched, status),
		"Creates":  (v.Kept == "" || v.Kept == "karakeep") && s.edits(r.Context(), service),
		"Groups":   groups,
		"List":     v.List,
		"Look":     look,
		"Managed":  managed,
		"More":     more,
		"Periods":  v.options("period", v.Period, periods...),
		"Places":   places,
		"Queue":    v.inQueue(),
		"Refused":  refused,
		"Saved":    service == "karakeep",
		"Service":  service,
		"Sorts":    v.options("sort", v.Sort, v.sorts()...),
		"Status":   s.relevant(v, briefing != nil, status),
		"Title":    v.title(),
		"Tops":     v.options("top", v.Top, v.tops()...),
		"View":     v,
	})
}

// heading names a day. On Hacker News the last two are by name, as hckrnews.com has them.
func (v view) heading(day time.Time) string {
	today := store.Midnight(time.Now())
	switch {
	case v.Source == "hn" && day.Equal(today):
		return "Today"
	case v.Source == "hn" && day.Equal(today.AddDate(0, 0, -1)):
		return "Yesterday"
	}
	return day.Format("Monday, 2 January")
}

// relevant are the statuses for the footer of the view's page: those of the services it is made from. Settings has
// every one.
func (s *server) relevant(v view, briefed bool, status []integration.Status) []integration.Status {
	var ids []string
	if v.Source == "queue" && v.Queued == "" {
		for _, q := range s.queueServices() {
			ids = append(ids, q.Name)
		}
	} else if v.Source == "saved" && (v.Kept == "" || v.Kept == "podcast") {
		ids = append(ids, integration.PocketCasts) // Which has the starred episodes.
		if v.Kept == "" {
			ids = append(ids, integration.Karakeep)
		}
	} else if service := v.service(); service != "" {
		ids = append(ids, service)
	} else {
		for _, each := range s.registry.All() {
			if m := each.Meta(); m.Source == v.Source {
				ids = append(ids, m.ID)
			}
		}
	}
	if briefed {
		ids = append(ids, integration.HomeAssistant)
	}
	return slices.DeleteFunc(slices.Clone(status), func(each integration.Status) bool {
		if each.ID != integration.AI {
			return !slices.Contains(ids, each.ID)
		}
		ranked := each.Name == integration.RankingJob && slices.Contains([]string{"feed", "hn", "podcast", "reddit", "youtube"}, v.Source)
		return !ranked && !(each.Name == integration.BriefingJob && briefed)
	})
}

// empty is what a page without any cards says instead.
type empty struct {
	Title, Line string
	Read        string // The address showing read stories too, when those are hidden.
}

// empty explains a page without cards, given whether it offers to connect a service, and whether there is anything on
// its days and anything its filter keeps.
func (s *server) empty(v view, connect, held, matched bool, status []integration.Status) empty {
	l := v.List
	switch {
	case l != nil && l.Service == "youtube":
		return empty{Title: "This Playlist Is Empty", Line: "Use Playlists on any video to add it here."}
	case l != nil && l.Service == "podcast":
		return empty{Title: "This Playlist Is Empty", Line: "Episodes added to it in Pocket Casts show here."}
	case l != nil && l.Nests:
		return empty{Title: "These Lists Are Empty", Line: "Stories added to them in Karakeep show here."}
	case l != nil && l.Editable:
		return empty{Title: "This List Is Empty", Line: "Use Add Link, or Move on a story in another list, to add to it."}
	case l != nil:
		return empty{Title: "This List Is Empty", Line: "Stories added to it in Karakeep show here."}
	case v.Kept == "podcast":
		return empty{Title: "No Starred Episodes", Line: "Press Star on an episode to keep it here and in Pocket Casts."}
	case v.Kept != "" && v.Kept != "karakeep":
		return empty{Title: "Nothing Saved Yet", Line: "Press Save on a story in " + savedLabel(v.Kept) + " to keep it here and in Karakeep."}
	case v.Source == "saved":
		return empty{Title: "Nothing Saved Yet", Line: "Press Save on any story, or use Add Link, to keep it here and in Karakeep."}
	case v.inQueue() && v.service() == "podcast" && connect:
		return empty{Title: "Nothing in Queue", Line: "Connect Pocket Casts to see Up Next and your playlists."}
	case v.Source == "inprogress":
		return empty{Title: "Nothing in Progress", Line: "Episodes you start here or in Pocket Casts show here until you finish them."}
	case v.Source == "unplayed":
		return empty{Title: "Nothing Unplayed", Line: "New episodes of the shows you follow in Pocket Casts show here until you play or archive them."}
	case v.inQueue() && v.service() == "podcast":
		return empty{Title: "Nothing in Queue", Line: "Press Queue on an episode to add it to Up Next until you play it."}
	case v.Queued == "book":
		return empty{Title: "Nothing in Queue", Line: "Books you are reading or want to read in BookOrbit show here."}
	case v.Queued == "stremio" && connect:
		return empty{Title: "Nothing in Queue", Line: "Connect Stremio to see what you are watching and your library."}
	case v.Queued == "stremio":
		return empty{Title: "Nothing in Queue", Line: "Shows and films you are watching in Stremio, or have in its library and haven't watched, show here."}
	case (v.Source == "queue" || v.Source == "own") && connect:
		return empty{Title: "Nothing in Queue", Line: "Press Queue on a video to keep it here, or connect YouTube to use your playlists."}
	case v.Source == "queue" || v.Source == "own":
		return empty{Title: "Nothing in Queue", Line: "Use Playlists on any video to keep it here until you take it out."}
	case v.Top == "homepage" && held && !matched:
		return empty{Title: "Nothing on the Homepage", Line: "None of these stories are on Hacker News's front page now. Choose All to see them."}
	case v.Unread && matched:
		return empty{Title: "All Caught Up", Line: "You have read everything here.", Read: v.With("unread", "")}
	case v.Source == "book":
		return empty{Title: "No Books Yet", Line: "Books you read or add in BookOrbit show here."}
	case v.Source == "podcast" && connect:
		return empty{Title: "No Episodes Yet", Line: "Connect Pocket Casts to add new episodes of the shows you follow."}
	case v.Source == "podcast":
		return empty{Title: "No New Episodes", Line: "New episodes of the shows you follow in Pocket Casts show here."}
	case v.Source == "stremio" && connect:
		return empty{Title: "Nothing from Stremio Yet", Line: "Connect Stremio to see what you are watching, new episodes and your library."}
	case v.Source == "stremio":
		return emptyTV(v.Sub)
	case v.Source == "youtube" && connect:
		return empty{Title: "No Videos Yet", Line: "Connect YouTube to add your subscriptions."}
	case v.Source == "youtube" && s.registry.Has(integration.Miniflux):
		return empty{Title: "No New Videos", Line: "Videos from your subscriptions show here."}
	case v.Source == "youtube":
		return empty{Title: "No New Videos"}
	case v.Source == "feed" && s.registry.Has(integration.Miniflux):
		return empty{Title: "No Feed Stories", Line: "Subscribe to feeds in Miniflux and they show here."}
	case v.Source == "feed":
		return empty{Title: "No Feed Stories"}
	}
	// Earlier days aren't fetched again, and the longer periods take turns.
	if v.Day == "" && v.Period == "" {
		name := map[string]string{"hn": "Hacker News", "reddit": "Reddit"}[v.Source]
		for _, s := range status {
			if s.Name == name && s.Next.After(time.Now()) {
				return empty{Title: "No Stories Yet", Line: "The next stories are fetched at " + s.Next.Format("3:04 pm") + "."}
			}
		}
	}
	return empty{Title: "No Stories Yet"}
}

// file gives cards whether they are saved, and the lists their menus show: every playlist for a video, or for an
// episode only those that hold it. A story has Karakeep's only on Saved, as Save only saves it elsewhere. Those in the
// list shown also get the ones they can move to.
func (s *server) file(ctx context.Context, groups []group, shown int64, saved bool) error {
	if err := s.nameChannels(ctx, groups); err != nil {
		return err
	}
	var urls []string
	for _, g := range groups {
		for _, c := range g.Cards {
			urls = append(urls, c.URL)
		}
	}
	kept, err := s.store.Kept(ctx, urls...)
	if err != nil {
		return err
	}
	for _, g := range groups {
		for n := range g.Cards {
			c := &g.Cards[n]
			if c.Held, c.Kept = kept[c.URL]; c.Source == "podcast" {
				c.Held, c.Kept = false, c.Bookmarked != 0 // Its star is in Pocket Casts, whatever Karakeep has.
			}
		}
	}
	connected := s.registry.Connected(ctx, integration.YouTube)
	for _, g := range groups {
		for n := range g.Cards {
			g.Cards[n].Picks = connected && g.Cards[n].Source == "youtube"
		}
	}
	lists, err := s.lists(ctx)
	if err != nil || len(lists) == 0 {
		return err
	}
	in, err := s.store.Placed(ctx, urls)
	if err != nil {
		return err
	}
	for _, g := range groups {
		for n := range g.Cards {
			c := &g.Cards[n]
			if in[store.Filing{List: store.QueueOwn, URL: c.URL}] && c.Watch == "later" {
				c.Watch = "" // It is on its way to a playlist.
			}
			var choices []choice
			var holders []int64
			for _, l := range lists {
				if in := in[store.Filing{List: l.ID, URL: c.URL}]; l.Service == c.Shelf() && (l.Editable || l.Service == "youtube" || in && l.Service == "podcast") {
					choices = append(choices, choice{l, in})
					c.Listed = c.Listed || in
				}
			}
			if c.Files = saved && c.Shelf() == "karakeep"; c.Files || c.Shelf() != "karakeep" {
				c.Lists = choices
			}
			for _, l := range choices {
				if l.In && l.Editable && slices.Contains(l.Above, shown) {
					holders = append(holders, l.ID)
				}
			}
			if shown == store.QueueOwn && c.Watch == "later" && c.Shelf() == "youtube" {
				holders = append(holders, store.QueueOwn)
			}
			for _, l := range choices {
				if len(holders) > 0 && l.Editable && !slices.Equal(holders, []int64{l.ID}) {
					c.From, c.Moves = shown, append(c.Moves, l)
				}
			}
		}
	}
	return nil
}

// number gives saved threads the comments and points of their stories, where those are here.
func (s *server) number(ctx context.Context, items []store.Item) error {
	var ids []string
	for _, i := range items {
		if i.Source != "hn" {
			ids = append(ids, i.Thread())
		}
	}
	stories, err := s.store.ByIDs(ctx, "hn", ids)
	numbers := map[string]store.Item{}
	for _, i := range stories {
		numbers[i.ExternalID] = i
	}
	for n := range items {
		if found, ok := numbers[items[n].Thread()]; ok {
			items[n].Comments, items[n].Points = found.Comments, found.Points
		}
	}
	return err
}

// nameChannels adds the IDs of followed channels to the videos shown that aren't items, whose pages would
// otherwise have nothing on them.
func (s *server) nameChannels(ctx context.Context, groups []group) error {
	unnamed := func(yield func(*card) bool) {
		for _, g := range groups {
			for n := range g.Cards {
				if c := &g.Cards[n]; c.ID == 0 && c.Source == "youtube" && !yield(c) {
					return
				}
			}
		}
	}
	var addresses []string
	for c := range unnamed {
		addresses = append(addresses, c.URL)
	}
	channels, err := s.store.Channels(ctx, addresses)
	for c := range unnamed {
		c.Channel = channels[c.URL]
	}
	return err
}
