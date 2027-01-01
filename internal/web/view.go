package web

import (
	"cmp"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/maxexcloo/today/internal/store"
)

type view struct {
	Day      string      // The newest day shown, or today when empty.
	In       string      // Where Search looks: a source, saved, a list's ID or hn-all, or "" for everything.
	Kept     string      // The only source or service shown in Saved, or "" for everything.
	Name     string      // The title of the channel, show or library shown.
	List     *store.List // The list shown, when Source is list.
	Period   string      // "" for days, or one of the longer periods on Reddit
	Progress string      // "" for all, or one of the store's.
	Query    string      // What Search looks for.
	Queued   string      // The only service shown in Queue, or "" for every one.
	Ranked   bool        // Whether a model scores stories, so that For You can be offered.
	Sort     string      // "" for the page's default, or new, old, top, balanced, short or title where it offers that
	Source   string      // A source, briefing, saved, search, queue, own for the Today playlist behind Queue, inprogress or unplayed for Pocket Casts' episodes there, or list
	Sub      string      // The only subreddit, or ID of the only channel, show or library, or group of Stremio's, shown, or "" for all.
	Top      string      // "" for all, 10, 20, half, or homepage on Hacker News
	Unread   bool
}

const pageSize = 100

// eagerTiles is how many thumbnails load at once, which fills the first screen.
const eagerTiles = 12

// service is the one whose lists the page is among, or "". Queue's page of every service can add to
// YouTube's.
func (v view) service() string {
	if v.List != nil {
		return v.List.Service
	}
	if v.Queued != "" {
		return v.Queued
	}
	return map[string]string{"inprogress": "podcast", "own": "youtube", "queue": "youtube", "saved": "karakeep", "unplayed": "podcast"}[v.Source]
}

// inQueue is whether the page is one of Queue's.
func (v view) inQueue() bool {
	return slices.Contains([]string{"book", "podcast", "stremio", "youtube"}, v.service())
}

// episodes is whether the page has only podcasts' episodes, which have a list of their own.
func (v view) episodes() bool {
	return v.Source == "podcast" || v.service() == "podcast" || v.Kept == "podcast"
}

// Stories is whether the page has only Hacker News's stories, which have rows of their own.
func (v view) Stories() bool { return v.Source == "hn" || v.Kept == "hn" }

// keeps is whether what is saved is under the view's part of Saved. What isn't an item here goes by its address.
func (v view) keeps(i store.Item) bool {
	switch v.Kept {
	case "":
		return true
	case "karakeep":
		return i.Karakeep
	case "podcast": // A bookmark of an episode isn't a star.
		return i.Source == "podcast"
	case "unsorted":
		return i.Unsorted
	}
	return story{i}.Kind() == v.Kept
}

// forYou is whether the view's page offers For You, which is then its default. Posts are scored only
// while new, so a period longer than a week holds too few that are for it to help.
func (v view) forYou() bool {
	return v.Ranked && (v.Period == "" || v.Period == "week") && slices.Contains([]string{"feed", "hn", "podcast", "reddit", "youtube"}, v.Source)
}

// sorts are the orders the view's page offers, each with its label, starting with the default.
func (v view) sorts() []string {
	var sorts []string
	switch {
	case v.ownOrder():
		first := "Playlist Order"
		if v.List == nil {
			first = "Reading First"
		}
		sorts = []string{first, "", "Newest", "new", "Oldest", "old"}
		if v.List != nil {
			sorts = append(sorts, "Shortest", "short")
		}
		return append(sorts, "Title", "title")
	case v.service() != "":
		sorts = []string{"Newest", "", "Oldest", "old"}
		if v.inQueue() && v.Queued != "stremio" {
			sorts = append(sorts, "Shortest", "short")
		}
		return append(sorts, "Title", "title")
	case v.Source == "book":
		return []string{"Newest", "", "Oldest", "old", "Title", "title"}
	case v.library():
		return []string{"Last Watched", "", "Title", "title"}
	case v.Source == "search" && v.In != allHackerNews: // Which has an order of its own.
		return []string{"Best Match", "", "Newest", "new", "Oldest", "old"}
	case v.Source == "hn":
		sorts = []string{"Newest", "new", "Most Points", "top"}
	case v.Source == "reddit" && v.Sub != "":
		sorts = []string{"Most Points", "top", "Newest", "new"}
	case v.Source == "reddit":
		sorts = []string{"Balanced", "balanced", "Most Points", "top", "Newest", "new"}
	case v.Source == "feed" || v.Source == "podcast" || v.Source == "youtube":
		sorts = []string{"Newest", "new"}
		if v.Sub == "" {
			sorts = append(sorts, "Balanced", "balanced")
		}
		if v.Source != "feed" {
			sorts = append(sorts, "Shortest", "short")
		}
	default:
		return nil
	}
	if v.forYou() {
		return append([]string{"For You", ""}, sorts...)
	}
	sorts[1] = ""
	return sorts
}

// ownOrder is whether what is shown has an order of its own: a playlist's, or that of the books in Queue.
func (v view) ownOrder() bool {
	return v.Queued == "book" || v.List != nil && v.List.Service != "karakeep"
}

// library is whether the page is one of Stremio's of its whole library.
func (v view) library() bool {
	return v.Source == "stremio" && (v.Sub == store.StremioShows || v.Sub == store.StremioFilms)
}

// across is whether the order is of everything from a source, rather than of each day.
func (v view) across() bool {
	return v.Sort == "short" && (v.Source == "podcast" || v.Source == "youtube")
}

// tops are the filters by points the view's page offers, each with its label.
func (v view) tops() []string {
	switch v.Source {
	case "hn": // In the order hckrnews.com has them.
		return []string{"Top 10", "10", "Top 20", "20", "Top 50%", "half", "Homepage", "homepage", "All", ""}
	case "reddit":
		return []string{"All", "", "Top 10", "10", "Top 20", "20", "Top 50%", "half"}
	}
	return nil
}

// periods are the lengths of time the view's page offers, each with its label.
func (v view) periods() []string {
	if v.Source != "reddit" {
		return nil
	}
	periods := []string{"Day", ""}
	for _, p := range longer {
		periods = append(periods, p.label, p.name)
	}
	return periods
}

// progresses are the filters by how far the reader is that the view's page offers, each with its label.
func (v view) progresses() []string {
	switch {
	case v.Source == "podcast" || v.Source == "book" || v.Queued != "" && v.Queued != "youtube":
		return []string{"All", "", "In Progress", store.Started, "Not Started", store.Unstarted}
	case v.library():
		return []string{"All", "", "Unwatched", store.Unwatched, "Watched", store.Watched}
	}
	return nil
}

// known leaves out the choices the page doesn't have.
func (v view) known() view {
	for _, each := range []struct {
		chosen  *string
		choices []string
	}{{&v.Sort, v.sorts()}, {&v.Top, v.tops()}, {&v.Progress, v.progresses()}} {
		if !slices.Contains(each.choices, *each.chosen) {
			*each.chosen = ""
		}
	}
	if v.In == allHackerNews { // Which gives its own pages, with what was read among the rest.
		v.Unread = false
	}
	return v
}

// choices are one of the bar's groups. Search's are places, with how many matches each has.
type choices struct {
	Name, Label string
	Options     []option
	Places      []place
}

// bar is what a page can be narrowed and sorted by, in the same order on each.
type bar struct {
	Chosen string // What is, for the button that phones have in its place.
	Groups []choices
}

func barOf(groups ...choices) *bar {
	var chosen []string
	groups = slices.DeleteFunc(groups, func(c choices) bool { return len(c.Options)+len(c.Places) == 0 })
	if len(groups) == 0 {
		return nil
	}
	for _, c := range groups {
		options := c.Options
		for _, p := range c.Places {
			options = append(options, p.option)
		}
		for _, o := range options {
			if o.Current && o.Label != "All" {
				chosen = append(chosen, o.Label)
			}
		}
	}
	return &bar{strings.Join(chosen, " · "), groups}
}

// bar is the page's, or nil when there is nothing to choose.
func (v view) bar() *bar {
	return barOf(
		choices{Name: "period", Label: "Period", Options: v.options("period", v.Period, v.periods()...)},
		choices{Name: "sort", Label: "Sort", Options: v.options("sort", v.Sort, v.sorts()...)},
		choices{Name: "filter", Label: "Filter", Options: v.options("top", v.Top, v.tops()...)},
		choices{Name: "filter", Label: "Filter", Options: v.options("progress", v.Progress, v.progresses()...)},
	)
}

// address is the view's page, at its source's own address where that has one. It leaves out the
// choices the page doesn't have.
func (v view) address() string {
	v = v.known()
	path := map[string]string{"book": "/books", "briefing": "/", "feed": "/feeds", "hn": "/hn", "inprogress": "/queue/in-progress", "own": "/queue/playlist", "podcast": "/podcasts", "queue": "/queue", "reddit": "/reddit", "saved": "/saved", "search": "/search", "stremio": "/tv", "unplayed": "/queue/unplayed", "youtube": "/youtube"}[v.Source]
	switch {
	case v.List != nil:
		path = v.List.Address()
	case v.Kept != "":
		path = "/saved/" + v.Kept
	case v.Queued != "":
		path = "/queue/" + v.Queued
	case v.Source == "hn" && v.Day != "":
		path = "/front"
	case v.Sub != "" && v.Source == "book":
		path = "/books/" + url.PathEscape(v.Sub)
	case v.Sub != "" && v.Source == "podcast":
		path = "/podcasts/" + url.PathEscape(v.Sub)
	case v.Sub != "" && v.Source == "stremio":
		path = "/tv/" + v.Sub
	case v.Sub != "" && v.Source == "youtube":
		path = "/channel/" + url.PathEscape(v.Sub)
	case v.Sub != "" && v.Sort == "new":
		path, v.Sort = "/r/"+url.PathEscape(v.Sub)+"/new", ""
	case v.Sub != "" && (v.Sort == "top" || v.Period != "" && !v.forYou()):
		path, v.Sort = "/r/"+url.PathEscape(v.Sub)+"/top", ""
	case v.Sub != "":
		path = "/r/" + url.PathEscape(v.Sub)
	}
	query := url.Values{}
	set := func(name, value string) {
		if value != "" {
			query.Set(name, value)
		}
	}
	set("day", v.Day)
	set("in", v.In)
	set("progress", v.Progress)
	set("q", v.Query)
	set("sort", v.Sort)
	if v.Source == "reddit" {
		set("t", v.Period)
	}
	set("top", v.Top)
	if v.Unread && v.Source == "briefing" { // Its address with unread was Hacker News's.
		set("hide", "read")
	} else if v.Unread {
		set("unread", "1")
	}
	if len(query) == 0 {
		return path
	}
	if strings.Contains(path, "?") { // As a playlist's does.
		return path + "&" + query.Encode()
	}
	return path + "?" + query.Encode()
}

// toward is another part of Queue or Saved with this one's choices, as far as it has them.
func (v view) toward(to view) view {
	to.Progress, to.Sort, to.Unread = v.Progress, v.Sort, v.Unread
	return to
}

// With is this view's address with one choice changed. Only the sidebar's links keep the day.
func (v view) With(name, value string) string {
	switch name {
	case "source":
		v.Kept, v.List, v.Queued, v.Source, v.Sub = "", nil, "", value, ""
		return v.address()
	case "book", "podcast", "reddit", "stremio", "youtube": // One of its subreddits, channels, shows, libraries or groups.
		v.Kept, v.List, v.Queued, v.Source, v.Sub = "", nil, "", name, value
		return v.address()
	}
	v.Day = ""
	switch name {
	case "day":
		v.Day = value
	case "in":
		v.In = value
	case "period":
		v.Period = value
	case "progress":
		v.Progress = value
	case "sort":
		v.Sort = value
	case "top":
		v.Top = value
	case "unread":
		v.Unread = value != ""
	}
	return v.address()
}

func (v view) options(name, current string, choices ...string) []option {
	var options []option
	for n := 0; n < len(choices); n += 2 {
		options = append(options, option{choices[n], v.With(name, choices[n+1]), choices[n+1] == current})
	}
	return options
}

// group is the pages that share a view and zoom: a source's own with its parts of Queue and Saved, and Queue's of
// every one.
func (v view) group() string {
	switch {
	case v.Source == "queue" && v.Queued == "":
		return "queue"
	case v.inQueue():
		return v.service()
	case v.Kept == "hn" || v.Kept == "podcast" || v.Kept == "reddit":
		return v.Kept
	case v.Source == "book" || v.Source == "hn" || v.Source == "podcast" || v.Source == "reddit" || v.Source == "stremio" || v.Source == "youtube":
		return v.Source
	}
	return "saved"
}

// title names the view's page in the browser's tabs.
func (v view) title() string {
	name := map[string]string{"book": "BookOrbit", "briefing": "Daily Briefing", "feed": "Feeds", "hn": "Hacker News", "inprogress": "In Progress", "own": store.QueueTitle + " Playlist", "podcast": "Pocket Casts", "queue": "Queue", "reddit": "Reddit", "saved": "Saved", "stremio": "Stremio", "unplayed": "Unplayed", "youtube": "YouTube"}[v.Source]
	if v.List != nil {
		name = v.List.Name()
	} else if v.Kept != "" {
		name = "Saved: " + savedLabel(v.Kept)
	} else if v.Queued != "" {
		name = queueLabel(v.Queued) + " Queue"
	} else if v.Sub != "" {
		name = cmp.Or(v.Name, "r/"+v.Sub)
	}
	return name + " · Today"
}

// Scored is whether the source's items have points to filter and sort by.
func (v view) Scored() bool { return v.Source == "hn" || v.Source == "reddit" }

// order sorts items given in the order the page has them in: a day's, or what is in Queue, Saved and Search, by
// default. For You sorts them by score in bands of ten, each in the order that is the default without it. Balanced
// takes each origin's best, or newest where there are no points, then each second-best and so on, in the same order in
// each round. Shortest has those of unknown length last.
func (v view) order(items []store.Item) []store.Item {
	if v.Sort == "" && v.forYou() {
		v.Ranked = false
		ranked := v.order(items)
		band := func(i store.Item) int { return min(i.Score, 99) / 10 }
		slices.SortStableFunc(ranked, func(x, y store.Item) int { return cmp.Compare(band(y), band(x)) })
		return ranked
	}
	by := v.Sort
	if by == "" {
		by = map[string]string{"feed": "new", "hn": "new", "podcast": "new", "reddit": "balanced", "youtube": "new"}[v.Source]
		if v.Source == "reddit" && v.Sub != "" {
			by = "top"
		}
	}
	ranked := slices.Clone(items)
	newest := func(x, y store.Item) int { return cmp.Or(y.At.Compare(x.At), cmp.Compare(y.ID, x.ID)) }
	best := func(x, y store.Item) int { return cmp.Or(cmp.Compare(y.Points, x.Points), newest(x, y)) }
	switch by {
	case "balanced":
		slices.SortStableFunc(ranked, best)
		placed, rounds := map[string]int{}, map[int64]int{}
		for _, i := range ranked {
			rounds[i.ID] = placed[i.Section]
			placed[i.Section]++
		}
		slices.SortStableFunc(ranked, func(x, y store.Item) int { return cmp.Compare(rounds[x.ID], rounds[y.ID]) })
	case "new":
		slices.SortStableFunc(ranked, newest)
	case "old":
		if v.ownOrder() || v.Source == "search" {
			slices.SortStableFunc(ranked, newest)
		}
		slices.Reverse(ranked) // The rest are given newest first, which for Saved is by when each was saved.
	case "short":
		slices.SortStableFunc(ranked, func(x, y store.Item) int {
			if (x.Length == 0) != (y.Length == 0) {
				return cmp.Compare(y.Length, x.Length)
			}
			return cmp.Compare(x.Length, y.Length)
		})
	case "title":
		slices.SortStableFunc(ranked, func(x, y store.Item) int { return cmp.Compare(fold(x.Title), fold(y.Title)) })
	case "top":
		slices.SortStableFunc(ranked, best)
	}
	return ranked
}

// choose filters and sorts items from one source, given newest first, with the unlikely ones apart.
// The top is the first of the chosen order on Reddit, or of Balanced or Most Points for For You, and
// always the most points on Hacker News, where Homepage is instead every story on its front page now.
func (v view) choose(items []store.Item) (likely, unlikely []store.Item) {
	by := v
	by.Ranked = false
	if v.Source == "hn" {
		by.Sort = "top"
	}
	ranked := by.order(items)
	if v.Top == "homepage" {
		ranked = slices.DeleteFunc(ranked, func(i store.Item) bool { return !i.Homepage })
	} else if v.Top != "" && v.Scored() {
		if v.Source == "hn" {
			ranked = pointed(ranked)
		}
		ranked = top(ranked, v.Top)
	}
	return v.split(ranked)
}

// hide leaves out what was read, when that is hidden. It is only for items already in order: reading one must not
// move the rest, as it would if they were balanced without it, as the next page would then start past some.
func (v view) hide(items []store.Item) []store.Item {
	return slices.DeleteFunc(slices.Clone(items), func(i store.Item) bool { return v.Unread && i.Seen() })
}

// pointed leaves out the stories without points, which are in no top.
func pointed(ranked []store.Item) []store.Item {
	return slices.DeleteFunc(ranked, func(i store.Item) bool { return i.Points <= 0 })
}

// top is the first of ranked items that a filter keeps.
func top(ranked []store.Item, filter string) []store.Item {
	limit := len(ranked)
	switch filter {
	case "10", "20":
		limit, _ = strconv.Atoi(filter)
	case "half":
		limit = (limit + 1) / 2
	}
	return ranked[:min(limit, len(ranked))]
}

// tiers are the smallest top that each of a day's stories on Hacker News is in, by their IDs. They go by the whole
// day, so no filter or order changes them.
func tiers(day []store.Item) map[int64]string {
	ranked := pointed(view{Source: "hn", Sort: "top"}.order(day))
	tiers := map[int64]string{}
	for _, tier := range []string{"half", "20", "10"} {
		for _, i := range top(ranked, tier) {
			tiers[i.ID] = tier
		}
	}
	return tiers
}

// split sorts items with the unlikely ones apart. It goes by the score alone, so that no press moves
// a story.
func (v view) split(items []store.Item) (likely, unlikely []store.Item) {
	for _, i := range items {
		if v.Ranked && i.Score < 30 {
			unlikely = append(unlikely, i)
		} else {
			likely = append(likely, i)
		}
	}
	return v.order(likely), v.order(unlikely)
}

// shelves are the books being read, those to read and the rest, each given and kept with the last added first.
// They aren't by day, as few are added on most.
func (v view) shelves(books []store.Item) []group {
	groups := []group{{day: "Reading"}, {day: "Want to Read"}, {day: "Recently Added"}}
	for _, i := range books {
		n := 2
		if i.BookStatus == store.WantToRead {
			n = 1
		} else if slices.Contains(store.ActiveBooks, i.BookStatus) {
			n = 0
		}
		if g := &groups[n]; !v.Unread || !i.Seen() {
			g.Cards = append(g.Cards, card{story: story{i}, Number: len(g.Cards) + 1})
		}
	}
	return groups
}

// page is the groups holding pageSize cards from first on, and whether any follow.
func page(groups []group, first int) (shown []group, further bool) {
	left, day := pageSize, ""
	eager := eagerTiles
	for _, g := range groups {
		skip := min(first, len(g.Cards))
		first -= skip
		g.Cards = g.Cards[skip:]
		if len(g.Cards) > left {
			g.Cards, further = g.Cards[:left], true
		}
		if len(g.Cards) == 0 {
			continue
		}
		left -= len(g.Cards)
		for n := range min(eager, len(g.Cards)) {
			g.Cards[n].Eager = true
			eager--
		}
		if g.day != day {
			g.Heading, day = g.day, g.day
		}
		shown = append(shown, g)
	}
	return shown, further
}

// position is how many cards come before an item's, or -1 when it has none.
func position(groups []group, id string) int {
	before := 0
	for _, g := range groups {
		if n := slices.IndexFunc(g.Cards, func(c card) bool { return c.ID != 0 && itoa(c.ID) == id }); n >= 0 {
			return before + n
		}
		before += len(g.Cards)
	}
	return -1
}

func cards(items []store.Item, first int) []card {
	var cards []card
	for n, i := range items {
		cards = append(cards, card{Item: i, Number: first + n})
	}
	return cards
}

// group is a run of a day's cards, a longer period's, Saved's, Queue's or a list's, under a heading when it is the first there.
type group struct {
	Heading, day string
	URL          string // Where the heading leads, or "".
	Row          bool   // Whether its thumbnails are in one row, with more to the side.
	Unlikely     bool
	Older        bool // Whether these were there on the last visit, unlike some above them.
	Cards        []card
}

// Square is whether every thumbnail is a show's square picture, rather than some being wide.
func (g group) Square() bool {
	return !slices.ContainsFunc(g.Cards, func(c card) bool { return c.Source != "podcast" })
}

// Covers is whether every thumbnail is a tall cover or poster.
func (g group) Covers() bool {
	return !slices.ContainsFunc(g.Cards, func(c card) bool { return !c.Cover() })
}
