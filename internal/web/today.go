package web

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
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

// periodTitle is the heading of the view's longer period, or "" when it has none.
func (v view) periodTitle() string {
	for _, p := range longer {
		if p.name == v.Period {
			return p.title
		}
	}
	return ""
}

// parseDay reads a day from an address.
func parseDay(day string) (time.Time, error) {
	parsed, err := time.ParseInLocation(time.DateOnly, day, time.Local)
	if err != nil {
		return time.Time{}, badRequest("Choose a day such as 2026-01-31")
	}
	return parsed, nil
}

// dated is what a page that goes by day, or by a longer period, holds.
type dated struct {
	groups        []group
	held, matched bool   // Whether there is anything here, and anything the filter keeps, read or not.
	next          string // The next earlier day with anything, or "".
}

// dated gives a view's longer period, or the two days up to the last, with a line where the reader was up to when they
// visited unless that is zero.
func (s *server) dated(ctx context.Context, v view, last, visited time.Time) (d dated, err error) {
	add := func(heading string, items []store.Item) {
		likely, unlikely := v.choose(items)
		d.held, d.matched = d.held || len(items) > 0, d.matched || len(likely)+len(unlikely) > 0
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
		if v.newest() {
			shown = slices.Concat(since(shown[0], visited, len(d.groups) > 0), shown[1:])
		}
		d.groups = append(d.groups, shown...)
	}
	if v.Period != "" {
		items, err := s.store.InPeriod(ctx, v.Source, v.Sub, v.Period)
		if err != nil {
			return d, err
		}
		add(v.periodTitle(), items)
		return d, nil
	}
	newest := last
	if v.Progress != "" && v.Day == "" { // Which few of the last days may have any of.
		day, any, err := s.store.Before(ctx, v.Source, v.Sub, v.Progress, v.Unread, last.AddDate(0, 0, 1))
		if err != nil {
			return d, err
		}
		if any {
			newest = store.Midnight(day)
		}
	}
	for n := range 2 {
		start := newest.AddDate(0, 0, -n)
		items, err := s.store.Between(ctx, v.Source, v.Sub, v.Progress, start, start.AddDate(0, 0, 1))
		if err != nil {
			return d, err
		}
		add(v.heading(start), items)
	}
	d.next, err = s.earlier(ctx, v, newest.AddDate(0, 0, -1))
	return d, err
}

// earlier is the last day before a time with anything of the view's, or "". Days without are skipped.
func (s *server) earlier(ctx context.Context, v view, end time.Time) (string, error) {
	day, any, err := s.store.Before(ctx, v.Source, v.Sub, v.Progress, v.Unread, end)
	if !any {
		return "", err
	}
	return day.Format(time.DateOnly), err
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
	v.Day, v.Sub, v.Progress, v.Top, v.Unread = query.Get("day"), r.PathValue("sub"), query.Get("progress"), query.Get("top"), query.Get("unread") == "1"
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
	if v.periodTitle() == "" {
		v.Period = ""
	}
	if v.Period != "" || v.across() {
		v.Day = ""
	}
	last := store.Midnight(time.Now())
	if v.Day != "" {
		if last, err = parseDay(v.Day); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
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
	v = v.known()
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
	held, matched := false, false // Whether there is anything here, and anything the filter keeps, read or not.
	// whole keeps, sorts and shows all that a page holds.
	whole := func(items []store.Item, err error) error {
		if err != nil {
			return err
		}
		held = len(items) > 0
		if items, err = s.progressed(r.Context(), v, items); err != nil {
			return err
		}
		matched = len(items) > 0
		if v.Source == "book" && v.Sort == "" {
			groups = v.shelves(items)
		} else {
			groups = append(groups, group{Cards: cards(v.hide(v.order(items)), 1)})
		}
		return nil
	}
	switch {
	case v.List != nil:
		err = whole(s.store.Contents(r.Context(), *v.List))
		for _, g := range groups {
			for n := range g.Cards {
				g.Cards[n].Music = v.List.Service == "youtube" && strings.EqualFold(strings.TrimSpace(v.List.Title), store.MusicTitle)
			}
		}
	case v.Source == "queue" || v.Source == "saved":
		if v.Kept == "hn" {
			err = s.number(r.Context(), kept)
		}
		err = whole(kept, err)
	case v.Source == "own":
		err = whole(s.store.OwnQueue(r.Context()))
	case v.Source == "inprogress":
		err = whole(s.store.InProgress(r.Context()))
	case v.Source == "unplayed":
		err = whole(s.store.Unplayed(r.Context()))
	case v.Source == "book":
		err = whole(s.store.Books(r.Context(), v.Sub))
	case v.Source == "stremio":
		groups, held, matched, err = s.tv(r.Context(), v, look.View() == "thumbnails")
	case v.across() && at != "":
		id, _ := strconv.ParseInt(at, 10, 64)
		var after int64
		after, err = s.store.ShortestPage(r.Context(), v.Source, v.Sub, v.Progress, v.Unread, id, pageSize)
		if query.Del("after"); after != 0 {
			query.Set("after", itoa(after))
		}
	case v.across():
		var items []store.Item
		after, _ := strconv.ParseInt(query.Get("after"), 10, 64)
		if items, err = s.store.Shortest(r.Context(), v.Source, v.Sub, v.Progress, v.Unread, after, pageSize+1); len(items) > pageSize {
			items = items[:pageSize]
			query.Set("after", itoa(items[pageSize-1].ID))
			older = "?" + query.Encode()
		}
		groups = append(groups, group{Cards: cards(items, 1)})
	default:
		visited := time.Time{}
		if v.Source == "hn" {
			if visited, err = s.lastVisit(r.Context()); err != nil {
				break
			}
		}
		var shown dated
		if shown, err = s.dated(r.Context(), v, last, visited); err == nil {
			groups, held, matched = shown.groups, shown.held, shown.matched
			if shown.next != "" {
				older = v.With("day", shown.next)
			}
		}
	}
	if err != nil {
		fail(w, err)
		return
	}
	from, _ := strconv.Atoi(query.Get("from"))
	if from = max(from, 0); v.across() {
		from = 0
	}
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
	if len(groups) == 0 && (v.across() || v.Progress != "" && v.Source == "podcast") { // Only then is it worth asking.
		held = v.Progress != ""
		if _, matched, err = s.store.Before(r.Context(), v.Source, v.Sub, v.Progress, false, last.AddDate(0, 0, 1)); err != nil {
			fail(w, err)
			return
		}
	}
	shown := store.NoList
	if v.List != nil {
		shown = v.List.ID
	} else if v.Source == "own" {
		shown = store.QueueOwn
	}
	if err := s.file(r.Context(), groups, lists, shown, service == "karakeep"); err != nil {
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
		"Bar":     v.bar(),
		"Connect": connect,
		"Edit":    v.bulk(groups, lists, shown),
		"Empty":   s.empty(v, connect.Name != "", held, matched, status),
		"Creates": (v.Kept == "" || v.Kept == "karakeep" || v.Kept == "unsorted") && s.edits(r.Context(), service),
		"Groups":  groups,
		"List":    v.List,
		"Look":    look,
		"Managed": managed,
		"More":    more,
		"Places":  places,
		"Queue":   v.inQueue(),
		"Refused": refused,
		"Saved":   service == "karakeep",
		"Service": service,
		"Status":  s.relevant(v, status),
		"Title":   v.title(),
		"View":    v,
	})
}

// visitGap is how long the reader is away before what they open next is another visit.
const visitGap = 30 * time.Minute

// lastVisit is when Hacker News was last open before this visit, on any device, or zero the first time.
func (s *server) lastVisit(ctx context.Context) (time.Time, error) {
	const name = "hn-visit"
	value, err := s.store.Setting(ctx, name)
	if err != nil {
		return time.Time{}, err
	}
	var before, last int64
	fmt.Sscan(value, &before, &last)
	now := time.Now()
	if now.Sub(time.Unix(last, 0)) >= visitGap {
		before = last
	}
	if before == 0 {
		return time.Time{}, s.store.SetSetting(ctx, name, fmt.Sprint("0 ", now.Unix()))
	}
	return time.Unix(before, 0), s.store.SetSetting(ctx, name, fmt.Sprintf("%d %d", before, now.Unix()))
}

// newest is whether the stories shown are in the order they came.
func (v view) newest() bool {
	return v.Sort == "new" || v.Sort == "" && v.sorts()[1] == "" && v.sorts()[0] == "Newest"
}

// since parts a day's stories, the newest first, at the last visit when that was on that day and something came
// after it, there or on a later day.
func since(day group, visited time.Time, later bool) []group {
	n := slices.IndexFunc(day.Cards, func(c card) bool { return !c.At.After(visited) })
	if n < 0 || n == 0 && !later || !store.Midnight(day.Cards[n].At).Equal(store.Midnight(visited)) {
		return []group{day}
	}
	before := day
	day.Cards, before.Cards, before.Older = day.Cards[:n], day.Cards[n:], true
	return []group{day, before}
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
func (s *server) relevant(v view, status []integration.Status) []integration.Status {
	var ids []string
	home := v.Source == "briefing"
	if home || v.Source == "queue" && v.Queued == "" {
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
	if home {
		ids = append(ids, integration.HomeAssistant)
	}
	return slices.DeleteFunc(slices.Clone(status), func(each integration.Status) bool {
		if each.ID != integration.AI {
			return !slices.Contains(ids, each.ID)
		}
		ranked := each.Name == integration.RankingJob && slices.Contains([]string{"feed", "hn", "podcast", "reddit", "youtube"}, v.Source)
		return !ranked && !(each.Name == integration.BriefingJob && home)
	})
}

// empty is what a page without any cards says instead.
type empty struct {
	Title, Line string
	Show        option // What shows the rest, when there is more that is hidden.
}

// allRead is what one says when only Hide Read leaves nothing on it.
func allRead(v view) empty {
	return empty{Title: "All Caught Up", Line: "You have read everything here.", Show: option{Label: "Show Read", URL: v.With("unread", "")}}
}

// progressed are the items with the view's progress. A playlist's episode that isn't an item yet wasn't started.
func (s *server) progressed(ctx context.Context, v view, items []store.Item) ([]store.Item, error) {
	if v.Progress == "" {
		return items, nil
	}
	has, err := s.store.Progressing(ctx, v.Progress)
	return slices.DeleteFunc(items, func(i store.Item) bool {
		return !has[i.ID] && !(i.ID == 0 && v.Progress == store.Unstarted)
	}), err
}

// empty explains a page without cards, given whether it offers to connect a service, and whether there is anything on
// its days and anything its filter keeps.
func (s *server) empty(v view, connect, held, matched bool, status []integration.Status) empty {
	l := v.List
	switch {
	case v.Unread && matched:
		return allRead(v)
	case held && !matched:
		clear, line := "progress", ""
		if v.Top != "" {
			clear = "top"
		}
		if v.Top == "homepage" {
			line = "None of these stories are on Hacker News's front page now."
		}
		return empty{Title: "Nothing Matches", Line: line, Show: option{Label: "Show All", URL: v.With(clear, "")}}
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
	case v.Kept == "unsorted":
		return empty{Title: "Nothing Unsorted", Line: "Links in Karakeep that are in none of your lists show here."}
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

// file gives cards whether they are saved, and whether they have a menu of lists and any holds them. A story has
// Karakeep's only on Saved, as Save only saves it elsewhere. Those in the list shown also get the ones they can move to.
func (s *server) file(ctx context.Context, groups []group, lists []store.List, shown int64, saved bool) error {
	if err := s.nameChannels(ctx, groups); err != nil {
		return err
	}
	urls, err := s.markKept(ctx, groups)
	if err != nil {
		return err
	}
	connected := s.registry.Connected(ctx, integration.YouTube)
	for _, g := range groups {
		for n := range g.Cards {
			g.Cards[n].Picks = connected && g.Cards[n].Source == "youtube"
		}
	}
	if len(lists) == 0 {
		return nil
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
			c.Here = shown > store.QueueOwn && in[store.Filing{List: shown, URL: c.URL}]
			var holders []int64
			choices := listsFor(lists, in, c.Item)
			c.Files = saved && c.Shelf() == "karakeep"
			c.Lists = len(choices) > 0 && (c.Files || c.Shelf() != "karakeep")
			for _, l := range choices {
				c.Listed = c.Listed || l.In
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

// markKept gives cards whether they are saved, and is all of their addresses.
func (s *server) markKept(ctx context.Context, groups []group) (urls []string, err error) {
	for _, g := range groups {
		for _, c := range g.Cards {
			urls = append(urls, c.URL)
		}
	}
	kept, err := s.store.Kept(ctx, urls...)
	if err != nil {
		return nil, err
	}
	for _, g := range groups {
		for n := range g.Cards {
			c := &g.Cards[n]
			if c.Held, c.Kept = kept[c.URL]; c.Source == "podcast" {
				c.Held, c.Kept = false, c.Bookmarked != 0 // Its star is in Pocket Casts, whatever Karakeep has.
			}
		}
	}
	return urls, nil
}

// number gives saved threads the comments and points of their stories, where those are known.
func (s *server) number(ctx context.Context, items []store.Item) error {
	var ids []string
	for _, i := range items {
		if i.Source != "hn" {
			ids = append(ids, i.Thread())
		}
	}
	numbers, err := s.store.ThreadNumbers(ctx, ids)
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
