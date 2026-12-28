package main

import (
	"cmp"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

const font = "inter-4.1.woff2"

//go:embed static templates
var files embed.FS

var pages = template.Must(template.New("").Funcs(template.FuncMap{"ago": ago, "domain": domain, "karakeep": func() bool { return false }, "local": local, "plural": plural}).ParseFS(files, "templates/*.gohtml"))

func (a *app) handler() http.Handler {
	a.pages = template.Must(pages.Clone()).Funcs(template.FuncMap{"karakeep": func() bool { return a.karakeep != nil }})
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", a.today)
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "ok") })
	mux.HandleFunc("GET /item/{id}", a.discussion(false))
	mux.HandleFunc("POST /item/{id}/rating", a.change("rating", map[string]any{"-1": -1, "0": 0, "1": 1}))
	mux.HandleFunc("POST /item/{id}/read", a.mark(a.store.open))
	mux.HandleFunc("POST /item/{id}/skip", a.mark(a.store.skip))
	mux.HandleFunc("POST /item/{id}/unskip", a.mark(a.store.unskip))
	mux.HandleFunc("POST /item/{id}/watch", a.change("watch", map[string]any{"": "", "later": "later", "watched": "watched"}))
	if a.karakeep != nil {
		mux.HandleFunc("POST /item/{id}/bookmark", a.bookmark)
		mux.HandleFunc("POST /item/{id}/move", a.moveItem)
		mux.HandleFunc("POST /save", a.save)
	}
	if a.karakeep != nil || a.youtube != nil {
		mux.HandleFunc("POST /item/{id}/lists", a.fileItem)
		mux.HandleFunc("POST /lists", a.createList)
		mux.HandleFunc("POST /lists/{id}", a.editList)
	}
	mux.HandleFunc("GET /media/", a.redlib.serveMedia)
	mux.HandleFunc("GET /search", a.searchPage)
	if a.ai != nil {
		mux.HandleFunc("GET /item/{id}/summary", a.discussion(true))
	}
	static := http.FileServerFS(files)
	mux.Handle("GET /static/", static)
	mux.HandleFunc("GET /static/"+font, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "max-age=31536000, immutable")
		static.ServeHTTP(w, r)
	})
	if a.youtube != nil {
		mux.HandleFunc("POST /youtube/connect", a.youtube.connect)
		mux.HandleFunc("GET /youtube/callback", a.youtube.callback)
	}
	protected := http.NewCrossOriginProtection().Handler(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; form-action 'self' https://accounts.google.com; frame-ancestors 'none'; frame-src https://www.youtube-nocookie.com; img-src 'self' https://i.ytimg.com")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		protected.ServeHTTP(w, r)
	})
}

func fail(w http.ResponseWriter, err error) {
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "Not found", http.StatusNotFound)
		return
	}
	log.Print(err)
	http.Error(w, "Something went wrong. Try again shortly.", http.StatusInternalServerError)
}

type view struct {
	Day    string // The newest day shown, or today when empty.
	List   string // The Karakeep list shown, which its filters keep.
	Period string // "" for days, or one of the longer periods on Reddit
	Sort   string // "" for the source's default, top, new on Reddit, or old or title for what is saved
	Source string // A source, bookmarked, later or list
	Sub    string // The only subreddit shown, or "" for all.
	Top    string // "" for everything, 10, 20 or half
	Unread bool
}

const pageSize = 100

// With is this view's address with one choice changed. Only the sidebar's links keep the day.
func (v view) With(name, value string) string {
	query := url.Values{}
	set := func(name, value string) {
		if value != "" {
			query.Set(name, value)
		}
	}
	if name != "source" || value == "reddit" {
		set("period", v.Period)
	}
	set("sort", v.Sort)
	if v.List != "" && name != "source" && name != "sub" {
		set("list", v.List)
	} else {
		set("source", v.Source)
	}
	if name == "source" || name == "sub" {
		set("day", v.Day)
	}
	if name != "source" {
		set("sub", v.Sub)
	}
	set("top", v.Top)
	if v.Unread {
		set("unread", "1")
	}
	query.Del(name)
	set(name, value)
	return "/?" + query.Encode()
}

// card is an item in a list, numbered within its day.
type card struct {
	item
	List   int64 // The list shown, when this is an entry there that isn't an item here.
	Lists  []choice
	From   int64    // The Karakeep list shown, when the card can move from it.
	Moves  []choice // The lists it can move to.
	Number int
}

// Entry is whether this is a Karakeep list's entry that isn't an item here.
func (c card) Entry() bool { return c.ID == 0 && c.Source == "feed" }

// group is a run of a day's cards, a longer period's, Bookmarked's, Later's or a list's, under a heading when it is the first there.
type group struct {
	Heading, day string
	Unlikely     bool
	Cards        []card
}

type option struct {
	Label, URL string
	Current    bool
}

// place is a sidebar link with how many stories wait there. Reddit's holds its subreddits, and
// YouTube's its playlists with how many videos they hold.
type place struct {
	option
	Path   string // A list's full path, for its tooltip.
	Count  int
	Source string // A source that can hold places, which names its cookie.
	Kind   string // What it holds, in the plural.
	Places []place
	Folded bool
}

// folded is whether part of the page was last left closed on this device.
func folded(r *http.Request, name string) bool {
	cookie, err := r.Cookie(name)
	return err == nil && cookie.Value == "folded"
}

func (v view) options(name, current string, choices ...string) []option {
	var options []option
	for n := 0; n < len(choices); n += 2 {
		options = append(options, option{choices[n], v.With(name, choices[n+1]), choices[n+1] == current})
	}
	return options
}

// places are the sidebar's sources, with unread counts for the two days up to last.
func (a *app) places(r *http.Request, v view, last time.Time, lists []place) ([]place, error) {
	tallies, err := a.store.tallies(r.Context(), last.AddDate(0, 0, -1), last.AddDate(0, 0, 1), v.Period)
	if err != nil {
		return nil, err
	}
	followed, err := a.store.setting(r.Context(), "subreddits")
	if err != nil {
		return nil, err
	}
	names := strings.Fields(followed)
	unread, waiting := map[string]int{}, map[string]int{}
	for _, t := range tallies {
		unread[t.Source] += t.Unread
		if t.Source == "reddit" {
			waiting[strings.ToLower(t.Section)] = t.Unread
			if followed == "" {
				names = append(names, t.Section)
			}
		}
	}
	current := func(name string) bool { return strings.EqualFold(name, v.Sub) }
	if v.Sub != "" && !slices.ContainsFunc(names, current) {
		names = append(names, v.Sub)
	}
	on := v
	on.Source = "reddit"
	var subreddits []place
	for _, name := range names {
		subreddits = append(subreddits, place{option: option{"r/" + name, on.With("sub", name), current(name)}, Count: waiting[strings.ToLower(name)]})
	}
	var places []place
	for _, source := range [][2]string{{"Hacker News", "hn"}, {"Reddit", "reddit"}, {"YouTube", "youtube"}, {"Feeds", "feed"}} {
		if source[1] == "feed" && a.miniflux == nil {
			continue
		}
		p := place{option: option{source[0], v.With("source", source[1]), source[1] == v.Source && v.Sub == ""}, Count: unread[source[1]], Source: source[1], Folded: folded(r, source[1])}
		if source[1] == "reddit" {
			p.Kind, p.Places = "Subreddits", subreddits
		} else if source[1] == "youtube" {
			p.Kind, p.Places = "Playlists", lists
		}
		slices.SortStableFunc(p.Places, func(x, y place) int { return cmp.Compare(strings.ToLower(x.Label), strings.ToLower(y.Label)) })
		places = append(places, p)
	}
	return places, nil
}

// listPlaces are links to a service's lists, except nested ones, which their parents' pages cover.
func listPlaces(lists []list, service string, current int64) []place {
	var places []place
	for _, l := range lists {
		if l.Service == service && len(l.Above) == 1 {
			places = append(places, place{option: option{l.Label, "/?list=" + itoa(l.ID), l.ID == current}, Count: l.Count, Path: l.Name()})
		}
	}
	return places
}

// layout is the view chosen on this device.
func layout(r *http.Request) string {
	if cookie, err := r.Cookie("view"); err == nil && cookie.Value == "list" {
		return "list"
	}
	return "cards"
}

// chooseLayout remembers a view asked for in the address, then goes back to the same page.
func chooseLayout(w http.ResponseWriter, r *http.Request) bool {
	query := r.URL.Query()
	chosen := query.Get("view")
	if chosen != "cards" && chosen != "list" {
		return false
	}
	http.SetCookie(w, &http.Cookie{Name: "view", Value: chosen, Path: "/", MaxAge: 365 * 24 * 60 * 60, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	query.Del("view")
	http.Redirect(w, r, (&url.URL{Path: r.URL.Path, RawQuery: query.Encode()}).String(), http.StatusSeeOther)
	return true
}

// otherLayout is this page's address in the other view.
func otherLayout(r *http.Request) string {
	query := r.URL.Query()
	query.Set("view", map[string]string{"cards": "list", "list": "cards"}[layout(r)])
	return "?" + query.Encode()
}

func midnight(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.Local)
}

func (a *app) today(w http.ResponseWriter, r *http.Request) {
	if chooseLayout(w, r) {
		return
	}
	query := r.URL.Query()
	v := view{query.Get("day"), "", query.Get("period"), query.Get("sort"), cmp.Or(query.Get("source"), "hn"), query.Get("sub"), query.Get("top"), query.Get("unread") == "1"}
	if v.Source != "reddit" {
		v.Period, v.Sub = "", ""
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
	last := midnight(time.Now())
	if v.Day != "" {
		parsed, err := time.ParseInLocation(time.DateOnly, v.Day, time.Local)
		if err != nil {
			http.Error(w, "Choose a day such as 2026-01-31", http.StatusBadRequest)
			return
		}
		last = parsed
	}

	lists, err := a.lists(r.Context())
	if err != nil {
		fail(w, err)
		return
	}
	var shown *list
	if id := query.Get("list"); id != "" {
		n := slices.IndexFunc(lists, func(l list) bool { return itoa(l.ID) == id })
		if n < 0 {
			fail(w, sql.ErrNoRows)
			return
		}
		shown, v.Source, v.Period, v.Sub = &lists[n], "list", "", ""
	}
	var current int64
	service := map[string]string{"bookmarked": "karakeep", "youtube": "youtube"}[v.Source]
	if shown != nil {
		current, service = shown.ID, shown.Service
	}
	sorts := []string{"Newest", "", "Most Points", "top"}
	if v.Source == "reddit" {
		sorts = []string{"Balanced", "", "Most Points", "top", "Newest", "new"}
		if v.Sub != "" {
			sorts = []string{"Most Points", "", "Newest", "new"}
		}
	}
	if service == "karakeep" {
		sorts = []string{"Newest", "", "Oldest", "old", "Title", "title"}
		if shown != nil {
			v.List = itoa(shown.ID)
		}
	}
	if !slices.Contains(sorts, v.Sort) {
		v.Sort = ""
	}
	tabs := listPlaces(lists, "karakeep", current)
	if v.Sort != "" {
		for n := range tabs {
			tabs[n].URL += "&sort=" + v.Sort
		}
	}
	playlists := listPlaces(lists, "youtube", current)
	places, err := a.places(r, v, last, playlists)
	if err != nil {
		fail(w, err)
		return
	}
	var groups []group
	older := ""
	if shown != nil {
		items, err := a.contents(r.Context(), *shown)
		if err != nil {
			fail(w, err)
			return
		}
		shownCards := cards(v.arrange(items), 1)
		for n := range shownCards {
			if shownCards[n].ID == 0 {
				shownCards[n].List = shown.ID
			}
		}
		groups = append(groups, group{Cards: shownCards})
	} else if v.Source == "later" {
		items, err := a.store.items(r.Context(), "watch = 'later'")
		if err != nil {
			fail(w, err)
			return
		}
		groups = append(groups, group{day: "Later", Cards: cards(items, 1)})
	} else if v.Source == "bookmarked" && a.karakeep != nil {
		items, err := a.bookmarked(r.Context())
		if err != nil {
			fail(w, err)
			return
		}
		groups = append(groups, group{day: "Bookmarked", Cards: cards(v.arrange(items), 1)})
	} else {
		add := func(heading, where string, args ...any) error {
			items, err := a.store.items(r.Context(), "source = ? AND (? = '' OR section = ? COLLATE NOCASE) AND "+where, append([]any{v.Source, v.Sub, v.Sub}, args...)...)
			if err != nil {
				return err
			}
			likely, unlikely := v.choose(items), []item(nil)
			if a.ai != nil {
				likely, unlikely = sink(likely)
				likely, unlikely = v.order(likely), v.order(unlikely)
			}
			groups = append(groups, group{day: heading, Cards: cards(likely, 1)}, group{day: heading, Unlikely: true, Cards: cards(unlikely, len(likely)+1)})
			return nil
		}
		if v.Period != "" {
			err = add(title, "id IN (SELECT item_id FROM listed WHERE period = ?)", v.Period)
		} else {
			for n := range 2 {
				start := last.AddDate(0, 0, -n)
				err = cmp.Or(err, add(start.Format("Monday, 2 January"), "at >= ? AND at < ?", start.Unix(), start.AddDate(0, 0, 1).Unix()))
			}
			older = v.With("day", last.AddDate(0, 0, -2).Format(time.DateOnly))
		}
		if err != nil {
			fail(w, err)
			return
		}
	}
	from, _ := strconv.Atoi(query.Get("from"))
	from = max(from, 0)
	groups, further := page(groups, from)
	moving := int64(0)
	if service == "karakeep" {
		moving = current
	}
	if err := a.file(r.Context(), groups, moving); err != nil {
		fail(w, err)
		return
	}
	more := older
	if further {
		query.Set("from", strconv.Itoa(from+pageSize))
		more = "/?" + query.Encode()
	}

	var refused []string
	if v.Source == "later" || shown != nil {
		if refused, err = a.store.refused(r.Context(), current); err != nil {
			fail(w, err)
			return
		}
	}
	briefing, err := a.showBriefing(r, v, last)
	if err != nil {
		fail(w, err)
		return
	}

	a.mu.Lock()
	var status []sourceStatus
	for _, s := range a.status {
		status = append(status, s)
	}
	a.mu.Unlock()
	slices.SortFunc(status, func(x, y sourceStatus) int { return cmp.Compare(x.Name, y.Name) })
	connect := (v.Source == "youtube" || v.Source == "later") && a.youtube != nil && !a.youtube.connected(r.Context())
	a.render(w, "today.gohtml", map[string]any{
		"Bookmarked": service == "karakeep",
		"Briefing":   briefing,
		"Connect":    connect,
		"Empty":      a.empty(v, shown, connect, status),
		"Creates":    service == "karakeep" && a.karakeep != nil || service == "youtube" && a.youtube != nil && a.youtube.connected(r.Context()),
		"Groups":     groups,
		"Layout":     layout(r),
		"Later":      v.Source == "later",
		"List":       shown,
		"Lists":      tabs,
		"More":       more,
		"Other":      otherLayout(r),
		"Periods":    v.options("period", v.Period, periods...),
		"Places":     places,
		"Refused":    refused,
		"Service":    service,
		"Sorts":      v.options("sort", v.Sort, sorts...),
		"Status":     status,
		"Title":      "Today",
		"Tops":       v.options("top", v.Top, "Everything", "", "Top 10", "10", "Top 20", "20", "Top 50%", "half"),
		"View":       v,
	})
}

// empty is what a page without any cards says instead.
type empty struct {
	Title, Line string
	Read        string // The address showing read stories too, when those are hidden.
}

func (a *app) empty(v view, l *list, connect bool, status []sourceStatus) empty {
	switch {
	case l != nil && l.Service == "youtube":
		return empty{Title: "This Playlist Is Empty", Line: "Use Lists on any video to add it here."}
	case l != nil && l.Nests:
		return empty{Title: "These Lists Are Empty", Line: "Use Lists on any story to add it to one."}
	case l != nil && l.Editable:
		return empty{Title: "This List Is Empty", Line: "Use Lists on any story, or Save Link, to add to it."}
	case l != nil:
		return empty{Title: "This List Is Empty", Line: "Stories added to it in Karakeep show here."}
	case v.Source == "bookmarked":
		return empty{Title: "No Bookmarks Yet", Line: "Press Bookmark on any story, or use Save Link, to keep it here and in Karakeep."}
	case v.Source == "later" && connect:
		return empty{Title: "Nothing for Later", Line: "Press Later on a video to keep it here, and connect YouTube to keep it in a playlist too."}
	case v.Source == "later":
		return empty{Title: "Nothing for Later", Line: "Press Later on a video to keep it here until you watch it."}
	case v.Unread:
		return empty{Title: "All Caught Up", Line: "You have read everything here.", Read: v.With("unread", "")}
	case v.Source == "youtube" && connect:
		return empty{Title: "No Videos Yet", Line: "Connect YouTube to add your subscriptions and playlists."}
	case v.Source == "youtube" && a.miniflux != nil:
		return empty{Title: "No New Videos", Line: "Videos from your subscriptions show here."}
	case v.Source == "youtube":
		return empty{Title: "No New Videos"}
	case v.Source == "feed" && a.miniflux != nil:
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

func cards(items []item, first int) []card {
	var cards []card
	for n, i := range items {
		cards = append(cards, card{item: i, Number: first + n})
	}
	return cards
}

// page is the groups holding pageSize cards from first on, and whether any follow.
func page(groups []group, first int) (shown []group, further bool) {
	left, day := pageSize, ""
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
		if g.day != day {
			g.Heading, day = g.day, g.day
		}
		shown = append(shown, g)
	}
	return shown, further
}

// Scored is whether the source's items have points to filter and sort by.
func (v view) Scored() bool { return v.Source == "hn" || v.Source == "reddit" }

// order sorts items given newest first. Balanced, Reddit's default, takes each subreddit's best
// post, then each second-best and so on, with the most points first in each round.
func (v view) order(items []item) []item {
	ranked := slices.Clone(items)
	if v.Sort == "new" || v.Sort == "" && v.Source != "reddit" {
		slices.SortFunc(ranked, func(x, y item) int { return cmp.Or(y.At.Compare(x.At), cmp.Compare(y.ID, x.ID)) })
		return ranked
	}
	slices.SortStableFunc(ranked, func(x, y item) int { return cmp.Compare(y.Points, x.Points) })
	if v.Sort == "" && v.Sub == "" {
		placed, rounds := map[string]int{}, map[int64]int{}
		for _, i := range ranked {
			rounds[i.ID] = placed[i.Section]
			placed[i.Section]++
		}
		slices.SortStableFunc(ranked, func(x, y item) int { return cmp.Compare(rounds[x.ID], rounds[y.ID]) })
	}
	return ranked
}

// arrange sorts what is saved, given with the newest added first.
func (v view) arrange(items []item) []item {
	switch v.Sort {
	case "old":
		slices.Reverse(items)
	case "title":
		slices.SortStableFunc(items, func(x, y item) int { return cmp.Compare(fold(x.Title), fold(y.Title)) })
	}
	return items
}

// choose filters and sorts items from one source, given newest first. The top is the first of the
// chosen order on Reddit, and always the most points on Hacker News.
func (v view) choose(items []item) []item {
	by := v
	if v.Source == "hn" {
		by.Sort = "top"
	}
	ranked := by.order(items)
	if v.Top != "" && v.Scored() {
		if v.Source == "hn" {
			ranked = slices.DeleteFunc(ranked, func(i item) bool { return i.Points <= 0 })
		}
		limit := len(ranked)
		switch v.Top {
		case "10", "20":
			limit, _ = strconv.Atoi(v.Top)
		case "half":
			limit = (limit + 1) / 2
		}
		ranked = ranked[:min(limit, len(ranked))]
	}
	return v.order(slices.DeleteFunc(ranked, func(i item) bool { return v.Unread && i.Read }))
}

// discussion shows an item's comments with any summary held, making one first when asked to.
func (a *app) discussion(summarise bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if chooseLayout(w, r) {
			return
		}
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		i, err := a.store.item(r.Context(), id)
		if err != nil {
			fail(w, err)
			return
		}
		var discussion thread
		failed := false
		if i.Discussed() {
			if discussion, err = a.thread(r.Context(), i); err != nil {
				log.Printf("Comments: %v", err)
				failed = true
			}
		}
		if err := a.store.open(r.Context(), id); err != nil {
			fail(w, err)
			return
		}
		summary := ""
		summarisable := a.ai != nil && count(discussion.Replies) >= minComments
		if summarisable {
			summary, err = a.savedSummary(r.Context(), i, discussion)
			if err == nil && summary == "" && summarise {
				summary, err = a.summarise(r.Context(), i, discussion)
			}
			if err != nil {
				log.Printf("Summary: %v", err)
			}
		}
		summaryFailed := err != nil
		lists, err := a.lists(r.Context())
		if err != nil {
			fail(w, err)
			return
		}
		shown := []group{{Cards: cards([]item{i}, 1)}}
		if err := a.file(r.Context(), shown, 0); err != nil {
			fail(w, err)
			return
		}
		places, err := a.places(r, view{Source: i.Source}, midnight(time.Now()), listPlaces(lists, "youtube", 0))
		if err != nil {
			fail(w, err)
			return
		}
		a.render(w, "item.gohtml", map[string]any{
			"Comments": max(i.Comments, count(discussion.Replies)), "Failed": failed, "Item": shown[0].Cards[0], "Layout": layout(r), "Other": otherLayout(r), "Places": places, "Summarisable": summarisable,
			"Summary": summary, "SummaryFailed": summaryFailed, "Thread": discussion, "Title": i.Title,
		})
	}
}

// Discussed is whether the item's comments can be shown here.
func (i item) Discussed() bool { return i.Source == "hn" || i.Source == "reddit" }

// change sets one of an item's columns to the posted value.
func (a *app) change(column string, values map[string]any) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		value, ok := values[r.FormValue("value")]
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if !ok || err != nil {
			http.Error(w, "Bad request", http.StatusBadRequest)
			return
		}
		_, err = a.store.item(r.Context(), id)
		if err == nil {
			err = a.store.exec(r.Context(), `UPDATE items SET `+column+` = ? WHERE id = ?`, value, id)
		}
		if err != nil {
			fail(w, err)
			return
		}
		if column == "watch" && a.youtube != nil {
			a.youtube.sync()
		}
		changed(w, r, id)
	}
}

// changed answers a button. The page's script changes the button itself; without it, go back to
// the same row.
func changed(w http.ResponseWriter, r *http.Request, id int64) {
	if r.Header.Get("Sec-Fetch-Dest") == "empty" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, cameFrom(r).String()+"#"+itoa(id), http.StatusSeeOther)
}

func (a *app) render(w http.ResponseWriter, name string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := a.pages.ExecuteTemplate(w, name, data); err != nil {
		log.Print(err)
	}
}

func ago(t time.Time) string {
	d := time.Since(t)
	unit, n := "Day", int(d.Hours()/24)
	switch {
	case d < time.Hour:
		unit, n = "Minute", max(1, int(d.Minutes()))
	case d < 24*time.Hour:
		unit, n = "Hour", int(d.Hours())
	case n >= 365:
		unit, n = "Year", n/365
	}
	return plural(n, unit) + " Ago"
}

func plural(n int, unit string) string {
	if n != 1 {
		unit += "s"
	}
	digits := strconv.Itoa(n)
	for i := len(digits) - 3; i > 0 && digits[i-1] != '-'; i -= 3 {
		digits = digits[:i] + "," + digits[i:]
	}
	return digits + " " + unit
}

func domain(address string) string {
	link, err := url.Parse(address)
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(link.Hostname(), "www.")
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
