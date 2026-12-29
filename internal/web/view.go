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
	Day    string      // The newest day shown, or today when empty.
	Kept   string      // The only source or service shown in Saved, or "" for everything.
	Name   string      // The title of the channel, show or library shown.
	List   *store.List // The list shown, when Source is list.
	Period string      // "" for days, or one of the longer periods on Reddit
	Queued string      // The only service shown in Queue, or "" for every one.
	Ranked bool        // Whether a model scores stories, so that For You can be offered.
	Sort   string      // "" for the page's default, new, top, balanced on Reddit, or old or title for what is saved
	Source string      // A source, saved, queue, own for the Today playlist behind Queue, inprogress or unplayed for Pocket Casts' episodes there, or list
	Sub    string      // The only subreddit, or ID of the only channel, show or library, or group of Stremio's, shown, or "" for all.
	Top    string      // "" for all, 10, 20, half, or homepage on Hacker News
	Unread bool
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
	case v.List != nil && v.List.Service != "karakeep":
		return []string{"Playlist Order", "", "Newest", "new", "Oldest", "old", "Title", "title"}
	case v.Queued == "book":
		return []string{"Reading First", "", "Newest", "new", "Oldest", "old", "Title", "title"}
	case v.service() != "":
		return []string{"Newest", "", "Oldest", "old", "Title", "title"}
	case v.Source == "hn":
		sorts = []string{"Newest", "new", "Most Points", "top"}
	case v.Source == "reddit" && v.Sub != "":
		sorts = []string{"Most Points", "top", "Newest", "new"}
	case v.Source == "reddit":
		sorts = []string{"Balanced", "balanced", "Most Points", "top", "Newest", "new"}
	case v.forYou():
		sorts = []string{"Newest", "new"}
	default:
		return nil
	}
	if v.forYou() {
		return append([]string{"For You", ""}, sorts...)
	}
	sorts[1] = ""
	return sorts
}

// tops are the filters the view's page offers, each with its label.
func (v view) tops() []string {
	switch v.Source {
	case "hn": // In the order hckrnews.com has them.
		return []string{"Top 10", "10", "Top 20", "20", "Top 50%", "half", "Homepage", "homepage", "All", ""}
	case "reddit":
		return []string{"All", "", "Top 10", "10", "Top 20", "20", "Top 50%", "half"}
	}
	return nil
}

// address is the view's page, at its source's own address where that has one. It leaves out the
// choices the page doesn't have.
func (v view) address() string {
	if !slices.Contains(v.sorts(), v.Sort) {
		v.Sort = ""
	}
	if !slices.Contains(v.tops(), v.Top) {
		v.Top = ""
	}
	path := map[string]string{"book": "/books", "feed": "/feeds", "hn": "/", "inprogress": "/queue/in-progress", "own": "/queue/playlist", "podcast": "/podcasts", "queue": "/queue", "reddit": "/reddit", "saved": "/saved", "stremio": "/tv", "unplayed": "/queue/unplayed", "youtube": "/youtube"}[v.Source]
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
	set("sort", v.Sort)
	if v.Source == "reddit" {
		set("t", v.Period)
	}
	set("top", v.Top)
	if v.Unread {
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
	case "period":
		v.Period = value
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
	name := map[string]string{"book": "BookOrbit", "feed": "Feeds", "hn": "Hacker News", "inprogress": "In Progress", "own": store.QueueTitle + " Playlist", "podcast": "Pocket Casts", "queue": "Queue", "reddit": "Reddit", "saved": "Saved", "stremio": "Stremio", "unplayed": "Unplayed", "youtube": "YouTube"}[v.Source]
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

// order sorts items given newest first. For You sorts them by score in bands of ten, each in the
// order that is the default without it. Balanced takes each subreddit's best post, then each
// second-best and so on, with the most points first in each round.
func (v view) order(items []store.Item) []store.Item {
	if v.Sort == "" && v.forYou() {
		v.Ranked = false
		ranked := v.order(items)
		band := func(i store.Item) int { return min(i.Score, 99) / 10 }
		slices.SortStableFunc(ranked, func(x, y store.Item) int { return cmp.Compare(band(y), band(x)) })
		return ranked
	}
	ranked := slices.Clone(items)
	if v.Sort == "new" || v.Sort == "" && v.Source != "reddit" {
		slices.SortFunc(ranked, func(x, y store.Item) int { return cmp.Or(y.At.Compare(x.At), cmp.Compare(y.ID, x.ID)) })
		return ranked
	}
	slices.SortStableFunc(ranked, func(x, y store.Item) int { return cmp.Compare(y.Points, x.Points) })
	if v.Sort == "balanced" || v.Sort == "" && v.Sub == "" {
		placed, rounds := map[string]int{}, map[int64]int{}
		for _, i := range ranked {
			rounds[i.ID] = placed[i.Section]
			placed[i.Section]++
		}
		slices.SortStableFunc(ranked, func(x, y store.Item) int { return cmp.Compare(rounds[x.ID], rounds[y.ID]) })
	}
	return ranked
}

// arrange sorts what is saved, given with the newest first, in a playlist's own order or with
// the books being read first.
func (v view) arrange(items []store.Item) []store.Item {
	if (v.Queued == "book" || v.List != nil && v.List.Service != "karakeep") && (v.Sort == "new" || v.Sort == "old") {
		store.Newest(items)
	}
	switch v.Sort {
	case "old":
		slices.Reverse(items)
	case "title":
		slices.SortStableFunc(items, func(x, y store.Item) int { return cmp.Compare(fold(x.Title), fold(y.Title)) })
	}
	return items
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
