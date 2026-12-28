package main

import (
	"cmp"
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"log"
	"maps"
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

var pages = template.Must(template.New("").Funcs(template.FuncMap{"ago": ago, "capital": capital, "domain": domain, "karakeep": func() bool { return false }, "local": local, "plural": plural, "source": func(kind string) string { return sourceNames[kind] }, "thousands": thousands}).ParseFS(files, "templates/*.gohtml"))

func (a *app) handler() http.Handler {
	a.pages = template.Must(pages.Clone()).Funcs(template.FuncMap{"karakeep": func() bool { return a.karakeep != nil }})
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", a.today(view{Source: "hn"}))
	mux.HandleFunc("GET /channel/{sub}", a.today(view{Source: "youtube"}))
	mux.HandleFunc("GET /feeds", a.today(view{Source: "feed"}))
	mux.HandleFunc("GET /front", a.today(view{Source: "hn"}))
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "ok") })
	mux.HandleFunc("GET /item", a.discussion)
	mux.HandleFunc("GET /item/{id}", a.discussion)
	mux.HandleFunc("GET /podcasts", a.today(view{Source: "podcast"}))
	mux.HandleFunc("GET /podcasts/{sub}", a.today(view{Source: "podcast"}))
	if a.podcasts != nil {
		mux.HandleFunc("GET /podcasts/connect", a.pairPage)
		mux.HandleFunc("POST /podcasts/connect", a.podcasts.connect)
	}
	mux.HandleFunc("GET /queue", a.today(view{Source: "queue"}))
	mux.HandleFunc("GET /queue/playlist", a.today(view{Source: "own"}))
	mux.HandleFunc("GET /queue/up-next", a.today(view{Source: "upnext"}))
	for _, s := range queueServices {
		mux.HandleFunc("GET /queue/"+s.Name, a.today(view{Source: "queue", Queued: s.Name}))
	}
	mux.HandleFunc("GET /r/{sub}/comments/{id}/{rest...}", a.discussion)
	mux.HandleFunc("GET /reddit", a.today(view{Source: "reddit"}))
	mux.HandleFunc("GET /youtube", a.today(view{Source: "youtube"}))
	for _, end := range []string{"", "/{$}"} { // Reddit's own addresses end in a slash.
		mux.HandleFunc("GET /r/{sub}"+end, a.today(view{Source: "reddit"}))
		mux.HandleFunc("GET /r/{sub}/new"+end, a.today(view{Source: "reddit", Sort: "new"}))
		mux.HandleFunc("GET /r/{sub}/top"+end, a.today(view{Source: "reddit", Sort: "top"}))
	}
	mux.HandleFunc("POST /item/{id}/rating", a.change("rating", map[string]any{"-1": -1, "0": 0, "1": 1}))
	mux.HandleFunc("POST /item/{id}/read", a.mark(a.store.open))
	mux.HandleFunc("POST /item/{id}/skip", a.mark(a.store.skip))
	mux.HandleFunc("POST /item/{id}/unskip", a.mark(a.store.unskip))
	mux.HandleFunc("POST /item/{id}/watch", a.change("watch", map[string]any{"": "", "later": "later", "watched": "watched"}))
	if a.karakeep != nil {
		mux.HandleFunc("GET /saved", a.today(view{Source: "saved"}))
		mux.HandleFunc("POST /item/{id}/move", a.moveItem)
		mux.HandleFunc("POST /item/{id}/save", a.saveItem)
		mux.HandleFunc("POST /save", a.save)
	}
	if a.karakeep != nil || a.podcasts != nil || a.youtube != nil {
		mux.HandleFunc("GET /lists/{id}", a.today(view{Source: "list"}))
		mux.HandleFunc("POST /item/{id}/lists", a.fileItem)
		mux.HandleFunc("POST /lists", a.createList)
		mux.HandleFunc("GET /lists/{id}/delete", a.manageList(true))
		mux.HandleFunc("GET /lists/{id}/rename", a.manageList(false))
		mux.HandleFunc("POST /lists/{id}/delete", a.deleteList)
		mux.HandleFunc("POST /lists/{id}/rename", a.renameList)
	}
	mux.HandleFunc("GET /media/", a.redlib.serveMedia)
	mux.HandleFunc("GET /search", a.searchPage)
	static := http.FileServerFS(files)
	mux.Handle("GET /static/", static)
	mux.HandleFunc("GET /static/"+font, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "max-age=31536000, immutable")
		static.ServeHTTP(w, r)
	})
	if a.youtube != nil {
		mux.HandleFunc("GET /playlist", a.today(view{Source: "list"}))
		mux.HandleFunc("POST /youtube/connect", a.youtube.connect)
		mux.HandleFunc("GET /youtube/callback", a.youtube.callback)
	}
	protected := http.NewCrossOriginProtection().Handler(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; form-action 'self' https://accounts.google.com; frame-ancestors 'none'; frame-src https://www.youtube-nocookie.com; img-src 'self' https://i.ytimg.com https://static.pocketcasts.com")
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
	Name   string // The title of the channel or show shown.
	List   *list  // The list shown, when Source is list.
	Period string // "" for days, or one of the longer periods on Reddit
	Queued string // The only service shown in Queue, or "" for every one.
	Ranked bool   // Whether a model scores stories, so that For You can be offered.
	Sort   string // "" for the page's default, new, top, balanced on Reddit, or old or title for what is saved
	Source string // A source, saved, queue, own for the Today playlist behind Queue, upnext for Up Next, or list
	Sub    string // The only subreddit, or ID of the only channel or show, shown, or "" for all.
	Top    string // "" for everything, 10, 20 or half
	Unread bool
}

const pageSize = 100

// service is the one whose lists the page is among, or "". Queue's page of every service can add to
// YouTube's.
func (v view) service() string {
	if v.List != nil {
		return v.List.Service
	}
	if v.Queued != "" {
		return v.Queued
	}
	return map[string]string{"own": "youtube", "queue": "youtube", "saved": "karakeep", "upnext": "podcast"}[v.Source]
}

// inQueue is whether the page is one of Queue's.
func (v view) inQueue() bool { return v.service() == "podcast" || v.service() == "youtube" }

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

// address is the view's page, at its source's own address where that has one. It leaves out the
// choices the page doesn't have.
func (v view) address() string {
	if !slices.Contains(v.sorts(), v.Sort) {
		v.Sort = ""
	}
	path := map[string]string{"feed": "/feeds", "hn": "/", "own": "/queue/playlist", "podcast": "/podcasts", "queue": "/queue", "reddit": "/reddit", "saved": "/saved", "upnext": "/queue/up-next", "youtube": "/youtube"}[v.Source]
	switch {
	case v.List != nil:
		path = v.List.Address()
	case v.Queued != "":
		path = "/queue/" + v.Queued
	case v.Source == "hn" && v.Day != "":
		path = "/front"
	case v.Sub != "" && v.Source == "podcast":
		path = "/podcasts/" + url.PathEscape(v.Sub)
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
	if v.Scored() {
		set("top", v.Top)
	}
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
		v.List, v.Queued, v.Source, v.Sub = nil, "", value, ""
		return v.address()
	case "podcast", "reddit", "youtube": // One of its subreddits, channels or shows.
		v.List, v.Queued, v.Source, v.Sub = nil, "", name, value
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

// card is an item in a list, numbered within its day.
type card struct {
	item
	Lists  []choice
	From   int64    // The list shown, when the card can move from it.
	Held   bool     // Whether a Karakeep list holds its link, so that it stays saved.
	Kept   bool     // Whether its link is saved here or in Karakeep.
	Moves  []choice // The lists it can move to.
	Number int
}

// Known is whether the card has a story's buttons: it is an item, or a list's entry, which becomes
// one once a button is pressed. Others are all of Hacker News's.
func (c card) Known() bool { return c.ID != 0 || c.Source != "hn" }

// group is a run of a day's cards, a longer period's, Saved's, Queue's or a list's, under a heading when it is the first there.
type group struct {
	Heading, day string
	Unlikely     bool
	Cards        []card
}

type option struct {
	Label, URL string
	Current    bool
}

// place is a link with how many stories wait or are kept there. Reddit's holds its subreddits, YouTube's its
// channels, Podcasts' its shows, and a service's in Queue its playlists.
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

// sources are what the sidebar lists, in its order, each on the pages of its section. Those whose lists
// run on the longest are last, as they push what follows out of sight.
var sources = []struct{ Label, Name, Section string }{
	{"Podcasts", "podcast", "Media"},
	{"YouTube", "youtube", "Media"},
	{"Hacker News", "hn", "News"},
	{"Feeds", "feed", "News"},
	{"Reddit", "reddit", "News"},
}

// sectionOf is the section a source is in, or "" for pages that belong to neither, such as Saved.
func sectionOf(source string) string {
	for _, s := range sources {
		if s.Name == source {
			return s.Section
		}
	}
	return ""
}

// sideSection is a section of the sidebar with its sources.
type sideSection struct {
	Label  string
	Places []place
}

// places are the sidebar's sections, or only the named one, with unread counts for the two days up to last.
func (a *app) places(r *http.Request, v view, only string, last time.Time) ([]sideSection, error) {
	tallies, err := a.store.tallies(r.Context(), last.AddDate(0, 0, -1), last.AddDate(0, 0, 1), v.Period)
	if err != nil {
		return nil, err
	}
	unread := map[string]int{}
	for _, t := range tallies {
		unread[t.Source] += t.Unread
	}
	visited, err := a.store.visited(r.Context())
	if err != nil {
		return nil, err
	}
	var sections []sideSection
	for _, s := range sources {
		if s.Name == "feed" && a.miniflux == nil || only != "" && s.Section != only {
			continue
		}
		p := place{option: option{s.Label, v.With("source", s.Name), s.Name == v.Source && v.Sub == ""}, Count: unread[s.Name], Source: s.Name}
		if kind := map[string]string{"podcast": "Shows", "reddit": "Subreddits", "youtube": "Channels"}[s.Name]; kind != "" {
			p.Kind, p.Fold, p.Folded = kind, s.Name, folded(r, s.Name)
			if only == "" && s.Section == "Media" { // Closed until opened there, as hundreds of channels would hide the news below.
				p.Fold = "all-" + s.Name
				cookie, err := r.Cookie(p.Fold)
				p.Folded = err != nil || cookie.Value != "open"
			}
			if p.Places, err = a.followed(r.Context(), v, s.Name, tallies, visited); err != nil {
				return nil, err
			}
		}
		if n := len(sections); n == 0 || sections[n-1].Label != s.Section {
			sections = append(sections, sideSection{Label: s.Section})
		}
		under := &sections[len(sections)-1]
		under.Places = append(under.Places, p)
	}
	return sections, nil
}

// followed are links to a source's subreddits, channels or shows, and to the one shown if it isn't among
// them, with the most visited first.
func (a *app) followed(ctx context.Context, v view, source string, tallies []tally, visited map[string]int) ([]place, error) {
	follows, err := a.store.follows(ctx, source)
	if err != nil {
		return nil, err
	}
	none, waiting := len(follows) == 0, map[string]int{}
	for _, t := range tallies {
		if t.Source == source {
			waiting[strings.ToLower(t.Origin)] = t.Unread
			if none && source == "reddit" { // Redlib hasn't been read yet.
				follows = append(follows, follow{t.Origin, "r/" + t.Origin})
			}
		}
	}
	current := func(f follow) bool { return source == v.Source && strings.EqualFold(f.ID, v.Sub) }
	if source == v.Source && v.Sub != "" && !slices.ContainsFunc(follows, current) {
		follows = append(follows, follow{v.Sub, cmp.Or(v.Name, "r/"+v.Sub)})
	}
	visits := func(f follow) int { return visited[strings.ToLower(visitName(source, f.ID))] }
	slices.SortStableFunc(follows, func(x, y follow) int {
		return cmp.Or(cmp.Compare(visits(y), visits(x)), cmp.Compare(strings.ToLower(x.Title), strings.ToLower(y.Title)), cmp.Compare(x.ID, y.ID))
	})
	var places []place
	for _, f := range follows {
		places = append(places, place{option: option{f.Title, v.With(source, f.ID), current(f)}, Count: waiting[strings.ToLower(f.ID)]})
	}
	return places, nil
}

// listPlaces are links to a service's lists, in the view's order, except nested ones, which their
// parents' pages cover.
func listPlaces(lists []list, service string, v view) []place {
	var places []place
	for _, l := range lists {
		if l.Service == service && len(l.Above) == 1 {
			places = append(places, place{option: option{l.Label, view{List: &l, Sort: v.Sort}.address(), v.List != nil && v.List.ID == l.ID}, Count: l.Count, Path: l.Name()})
		}
	}
	return places
}

// setting is something the reader can choose about how pages look, kept in a cookie and shown as a
// row of the View menu.
type setting struct {
	Name    string
	Values  []string
	Default string
	Each    bool // Whether each group of pages keeps its own.
}

var settings = []setting{
	{"view", []string{"cards", "list", "thumbnails"}, "cards", true},
	{"zoom", []string{"75", "100", "125", "150"}, "100", true},
	{"width", []string{"fixed", "full"}, "fixed", false},
	{"theme", []string{"automatic", "light", "dark"}, "automatic", false},
	{"colour", []string{"automatic", "red", "orange", "green", "blue", "purple"}, "automatic", false},
}

// group is the pages that share a view and zoom.
func (v view) group() string {
	switch {
	case v.inQueue():
		return "youtube"
	case v.Source == "hn" || v.Source == "podcast" || v.Source == "reddit" || v.Source == "youtube":
		return v.Source
	}
	return "saved"
}

// look is how a page is shown.
type look struct {
	Chosen map[string]string // The value of each setting.
	Rows   []row
}

type row struct {
	setting
	Options    []option
	Less, More string // The addresses of the values beside the current one, or "" at either end.
}

// Accent is the colour shown, which follows the view unless one is chosen.
func (l look) Accent() string {
	if chosen := l.Chosen["colour"]; chosen != "automatic" {
		return chosen
	}
	if l.Chosen["view"] == "list" {
		return "orange"
	}
	return "red"
}

// chooseLook is how to show the view's page, as chosen on this device or else as its source's own
// site does, and the menu to change it. Without names the settings and values that would do nothing
// there. A choice in the address is remembered, then done is true as it goes back to the same page.
func chooseLook(w http.ResponseWriter, r *http.Request, v view, without ...string) (l look, done bool) {
	l.Chosen = map[string]string{}
	asked, query := r.URL.Query(), r.URL.Query()
	for _, s := range settings {
		query.Del(s.Name)
	}
	for _, s := range settings {
		l.Chosen[s.Name] = s.Default
		if slices.Contains(without, s.Name) {
			continue
		}
		s.Values = slices.DeleteFunc(slices.Clone(s.Values), func(value string) bool { return slices.Contains(without, value) })
		name := s.Name
		if s.Each {
			name += "-" + v.group()
		}
		if own := map[string]string{"view-hn": "list", "view-podcast": "thumbnails", "view-youtube": "thumbnails"}[name]; slices.Contains(s.Values, own) {
			l.Chosen[s.Name] = own
		}
		if cookie, err := r.Cookie(name); err == nil && slices.Contains(s.Values, cookie.Value) {
			l.Chosen[s.Name] = cookie.Value
		}
		if value := asked.Get(s.Name); slices.Contains(s.Values, value) {
			http.SetCookie(w, &http.Cookie{Name: name, Value: value, Path: "/", MaxAge: 365 * 24 * 60 * 60, HttpOnly: true, SameSite: http.SameSiteLaxMode})
			done = true
		}
		each := row{setting: s}
		for _, value := range s.Values {
			link := maps.Clone(query)
			link.Set(s.Name, value)
			each.Options = append(each.Options, option{value, "?" + link.Encode(), value == l.Chosen[s.Name]})
		}
		current := slices.Index(s.Values, l.Chosen[s.Name])
		if current > 0 {
			each.Less = each.Options[current-1].URL
		}
		if current < len(s.Values)-1 {
			each.More = each.Options[current+1].URL
		}
		l.Rows = append(l.Rows, each)
	}
	if done {
		http.Redirect(w, r, (&url.URL{Path: r.URL.Path, RawQuery: query.Encode()}).String(), http.StatusSeeOther)
	}
	return l, done
}

func midnight(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.Local)
}

// today shows the page a view names, with the rest of its choices from the address.
func (a *app) today(v view) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { a.show(w, r, v) }
}

func (a *app) show(w http.ResponseWriter, r *http.Request, v view) {
	query := r.URL.Query()
	v.Ranked = a.ai != nil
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
	if v.Sub != "" && v.Source != "reddit" {
		var err error
		if v.Name, err = a.store.originName(r.Context(), v.Source, v.Sub); err != nil {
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
	if id := query.Get("list"); r.URL.Path == "/playlist" && id != "" {
		own, err := a.store.setting(r.Context(), "youtube-playlist")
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
		n := slices.IndexFunc(lists, func(l list) bool {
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
	look, done := chooseLook(w, r, v)
	if done {
		return
	}
	if !slices.Contains(v.sorts(), v.Sort) {
		v.Sort = ""
	}
	service := v.service()
	a.visit(r, v)
	var places []sideSection
	if v.inQueue() {
		places, err = a.queuePlaces(r, v, lists)
	} else {
		places, err = a.places(r, v, sectionOf(v.Source), last)
	}
	if err != nil {
		fail(w, err)
		return
	}
	var tabs []place
	if service == "karakeep" {
		tabs = listPlaces(lists, service, v)
	}
	var groups []group
	older := ""
	if v.List != nil {
		items, err := a.contents(r.Context(), *v.List)
		if err != nil {
			fail(w, err)
			return
		}
		groups = append(groups, group{Cards: cards(v.arrange(items), 1)})
	} else if v.Source == "queue" {
		items, heading, err := a.queue(r.Context(), v.Queued)
		if err != nil {
			fail(w, err)
			return
		}
		groups = append(groups, group{day: heading, Cards: cards(v.arrange(items), 1)})
	} else if v.Source == "own" {
		items, err := a.ownQueue(r.Context())
		if err != nil {
			fail(w, err)
			return
		}
		groups = append(groups, group{Cards: cards(v.arrange(items), 1)})
	} else if v.Source == "upnext" {
		items, err := a.upNext(r.Context())
		if err != nil {
			fail(w, err)
			return
		}
		groups = append(groups, group{Cards: cards(v.arrange(items), 1)})
	} else if v.Source == "saved" {
		items, err := a.saved(r.Context())
		if err != nil {
			fail(w, err)
			return
		}
		groups = append(groups, group{day: "Saved", Cards: cards(v.arrange(items), 1)})
	} else {
		add := func(heading, where string, args ...any) error {
			items, err := a.store.items(r.Context(), "source = ? AND (? = '' OR "+itsOrigin+" = ? COLLATE NOCASE) AND "+where, append([]any{v.Source, v.Sub, v.Sub}, args...)...)
			if err != nil {
				return err
			}
			likely, unlikely := v.choose(items)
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
			next, any := last.AddDate(0, 0, -2), true
			if v.Name != "" && err == nil { // A channel or show can be quiet for weeks.
				next, any, err = a.store.before(r.Context(), v.Source, v.Sub, next.AddDate(0, 0, 1))
			}
			if any {
				older = v.With("day", next.Format(time.DateOnly))
			}
		}
		if err != nil {
			fail(w, err)
			return
		}
	}
	from, _ := strconv.Atoi(query.Get("from"))
	from = max(from, 0)
	groups, further := page(groups, from)
	shown := noList
	if v.List != nil {
		shown = v.List.ID
	} else if v.Source == "own" {
		shown = queueOwn
	}
	if err := a.file(r.Context(), groups, shown); err != nil {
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
		lines, err := a.store.refused(r.Context(), each, max(shown, queueOwn))
		if err != nil {
			fail(w, err)
			return
		}
		refused = append(refused, lines...)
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
	connected := a.youtube != nil && a.youtube.connected(r.Context())
	connect := a.connect(r.Context(), v)
	var managed []list
	for _, l := range lists {
		if l.Service == service {
			managed = append(managed, l)
		}
	}
	slices.SortStableFunc(managed, func(x, y list) int { return cmp.Compare(strings.ToLower(x.Name()), strings.ToLower(y.Name())) })
	a.render(w, "today.gohtml", map[string]any{
		"Briefing":   briefing,
		"Connect":    connect,
		"Empty":      a.empty(v, connect.Name != "", status),
		"Creates":    service == "karakeep" && a.karakeep != nil || service == "youtube" && connected,
		"Everything": view{Source: "saved", Sort: v.Sort}.address(),
		"Groups":     groups,
		"List":       v.List,
		"Look":       look,
		"Managed":    managed,
		"More":       more,
		"Periods":    v.options("period", v.Period, periods...),
		"Places":     places,
		"Queue":      v.inQueue(),
		"Refused":    refused,
		"Saved":      service == "karakeep",
		"Service":    service,
		"Sorts":      v.options("sort", v.Sort, v.sorts()...),
		"Status":     status,
		"Tabs":       tabs,
		"Title":      v.title(),
		"Tops":       v.options("top", v.Top, "Everything", "", "Top 10", "10", "Top 20", "20", "Top 50%", "half"),
		"View":       v,
	})
}

// connection is a service the page offers to connect.
type connection struct{ Address, Name, Use string }

// connect is the service the view's page is for, if it isn't connected. Queue's page of every service
// offers only YouTube, as its Queue button is on stories too.
func (a *app) connect(ctx context.Context, v view) connection {
	service := v.service()
	if v.Source == "podcast" || v.Source == "youtube" {
		service = v.Source
	}
	switch {
	case v.List != nil:
	case service == "podcast" && a.podcasts != nil && !a.podcasts.connected(ctx):
		return connection{"/podcasts/connect", "Pocket Casts", "to add the shows you follow, Up Next and your playlists"}
	case service == "youtube" && a.youtube != nil && !a.youtube.connected(ctx):
		return connection{"/youtube/connect", "YouTube", "to add your subscriptions and playlists, and keep Queue in one"}
	}
	return connection{}
}

// title names the view's page in the browser's tabs.
func (v view) title() string {
	name := map[string]string{"feed": "Feeds", "hn": "Hacker News", "own": playlistTitle + " Playlist", "podcast": "Podcasts", "queue": "Queue", "reddit": "Reddit", "saved": "Saved", "upnext": "Up Next", "youtube": "YouTube"}[v.Source]
	if v.List != nil {
		name = v.List.Name()
	} else if v.Queued != "" {
		name = queueLabel(v.Queued) + " Queue"
	} else if v.Sub != "" {
		name = cmp.Or(v.Name, "r/"+v.Sub)
	}
	return name + " · Today"
}

// empty is what a page without any cards says instead.
type empty struct {
	Title, Line string
	Read        string // The address showing read stories too, when those are hidden.
}

func (a *app) empty(v view, connect bool, status []sourceStatus) empty {
	l := v.List
	switch {
	case l != nil && l.Service == "youtube":
		return empty{Title: "This Playlist Is Empty", Line: "Use Lists on any video to add it here."}
	case l != nil && l.Service == "podcast":
		return empty{Title: "This Playlist Is Empty", Line: "Episodes added to it in Pocket Casts show here."}
	case l != nil && l.Nests:
		return empty{Title: "These Lists Are Empty", Line: "Use Lists on any story to add it to one."}
	case l != nil && l.Editable:
		return empty{Title: "This List Is Empty", Line: "Use Lists on any story, or Add Link, to add to it."}
	case l != nil:
		return empty{Title: "This List Is Empty", Line: "Stories added to it in Karakeep show here."}
	case v.Source == "saved":
		return empty{Title: "Nothing Saved Yet", Line: "Press Save on any story, or use Add Link, to keep it here and in Karakeep."}
	case v.inQueue() && v.service() == "podcast" && connect:
		return empty{Title: "Nothing in Queue", Line: "Connect Pocket Casts to see Up Next and your playlists."}
	case v.inQueue() && v.service() == "podcast":
		return empty{Title: "Nothing in Queue", Line: "Press Queue on an episode to add it to Up Next until you play it."}
	case (v.Source == "queue" || v.Source == "own") && connect:
		return empty{Title: "Nothing in Queue", Line: "Press Queue on a video to keep it here, and connect YouTube to keep it in a playlist too."}
	case v.Source == "queue" || v.Source == "own":
		return empty{Title: "Nothing in Queue", Line: "Press Queue on a video to keep it here until you watch it."}
	case v.Unread:
		return empty{Title: "All Caught Up", Line: "You have read everything here.", Read: v.With("unread", "")}
	case v.Source == "podcast" && connect:
		return empty{Title: "No Episodes Yet", Line: "Connect Pocket Casts to add new episodes of the shows you follow."}
	case v.Source == "podcast":
		return empty{Title: "No New Episodes", Line: "New episodes of the shows you follow in Pocket Casts show here."}
	case v.Source == "youtube" && connect:
		return empty{Title: "No Videos Yet", Line: "Connect YouTube to add your subscriptions."}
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

// order sorts items given newest first. For You sorts them by score in bands of ten, each in the
// order that is the default without it. Balanced takes each subreddit's best post, then each
// second-best and so on, with the most points first in each round.
func (v view) order(items []item) []item {
	if v.Sort == "" && v.forYou() {
		v.Ranked = false
		ranked := v.order(items)
		band := func(i item) int { return min(i.Score, 99) / 10 }
		slices.SortStableFunc(ranked, func(x, y item) int { return cmp.Compare(band(y), band(x)) })
		return ranked
	}
	ranked := slices.Clone(items)
	if v.Sort == "new" || v.Sort == "" && v.Source != "reddit" {
		slices.SortFunc(ranked, func(x, y item) int { return cmp.Or(y.At.Compare(x.At), cmp.Compare(y.ID, x.ID)) })
		return ranked
	}
	slices.SortStableFunc(ranked, func(x, y item) int { return cmp.Compare(y.Points, x.Points) })
	if v.Sort == "balanced" || v.Sort == "" && v.Sub == "" {
		placed, rounds := map[string]int{}, map[int64]int{}
		for _, i := range ranked {
			rounds[i.ID] = placed[i.Section]
			placed[i.Section]++
		}
		slices.SortStableFunc(ranked, func(x, y item) int { return cmp.Compare(rounds[x.ID], rounds[y.ID]) })
	}
	return ranked
}

// arrange sorts what is saved, given with the newest first or in a playlist's own order.
func (v view) arrange(items []item) []item {
	if v.List != nil && v.List.Service != "karakeep" && (v.Sort == "new" || v.Sort == "old") {
		newest(items)
	}
	switch v.Sort {
	case "old":
		slices.Reverse(items)
	case "title":
		slices.SortStableFunc(items, func(x, y item) int { return cmp.Compare(fold(x.Title), fold(y.Title)) })
	}
	return items
}

// choose filters and sorts items from one source, given newest first, with the unlikely ones apart.
// The top is the first of the chosen order on Reddit, or of Balanced or Most Points for For You, and
// always the most points on Hacker News.
func (v view) choose(items []item) (likely, unlikely []item) {
	by := v
	by.Ranked = false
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
	unread := func(items []item) []item {
		return slices.DeleteFunc(items, func(i item) bool { return v.Unread && i.Read })
	}
	// Reading one must not move the rest, as it would if they were balanced without it: the next page
	// would then start past some.
	likely, unlikely = v.split(ranked)
	return unread(likely), unread(unlikely)
}

// split sorts items with the unlikely ones apart. It goes by the score alone, so that no press moves
// a story.
func (v view) split(items []item) (likely, unlikely []item) {
	for _, i := range items {
		if v.Ranked && i.Score < 30 {
			unlikely = append(unlikely, i)
		} else {
			likely = append(likely, i)
		}
	}
	return v.order(likely), v.order(unlikely)
}

// discussed is the item whose comments an address is for, with the original thread's address when
// that is in the same form.
func (a *app) discussed(r *http.Request) (i item, original string, err error) {
	id := r.PathValue("id")
	var items []item
	switch {
	case r.PathValue("sub") != "":
		original = a.redlib.public + r.URL.EscapedPath()
		items, err = a.store.items(r.Context(), "source = 'reddit' AND external_id = ?", id)
	case id != "":
		items, err = a.store.items(r.Context(), "id = ?", id)
		items = slices.DeleteFunc(items, func(i item) bool { return i.Page() != r.URL.Path })
	default:
		if id = threadID(hackerNewsThread + r.FormValue("id")); id != "" {
			original = hackerNewsThread + id
			items, err = a.store.items(r.Context(), "source = 'hn' AND external_id = ?", id)
			if err == nil && len(items) == 0 {
				i, err = a.savedThread(r.Context(), id)
				return i, original, err
			}
		}
	}
	if err == nil && len(items) == 0 {
		err = sql.ErrNoRows
	}
	return append(items, item{})[0], original, err
}

// savedThread is the item for a Hacker News thread that is held only by its own address, such as a
// bookmark in Karakeep. It is stored now that it is opened if it wasn't yet.
func (a *app) savedThread(ctx context.Context, id string) (item, error) {
	like := "%news.ycombinator.com/item?%id=" + id + "%"
	from := `SELECT url FROM items WHERE source IN ('feed', 'link') AND url LIKE ?1`
	if a.karakeep != nil {
		from = `SELECT url FROM (` + from + ` UNION SELECT url FROM ` + inKarakeep + ` WHERE url LIKE ?1)`
	}
	rows, err := a.store.db.QueryContext(ctx, from+` ORDER BY url`, like)
	if err != nil {
		return item{}, err
	}
	defer rows.Close()
	held := ""
	for rows.Next() {
		var address string
		if err := rows.Scan(&address); err != nil {
			return item{}, err
		}
		if threadID(address) == id {
			held = address
		}
	}
	if err := rows.Err(); err != nil {
		return item{}, err
	}
	rows.Close()
	if held == "" {
		return item{}, sql.ErrNoRows
	}
	return a.entryItem(ctx, held, "karakeep")
}

// discussion shows an item's comments with any summary held, making one first when asked to.
func (a *app) discussion(w http.ResponseWriter, r *http.Request) {
	i, original, err := a.discussed(r)
	if errors.Is(err, sql.ErrNoRows) && original != "" {
		a.missing(w, r, original)
		return
	}
	if err != nil {
		fail(w, err)
		return
	}
	at := view{Source: "reddit"}
	if i.Thread() != "" {
		at.Source = "hn"
	}
	look, done := chooseLook(w, r, at, "thumbnails")
	if done {
		return
	}
	var discussion thread
	failed := false
	if discussion, err = a.thread(r.Context(), i); err != nil {
		log.Printf("Comments: %v", err)
		failed = true
	}
	if err := a.store.open(r.Context(), i.ID); err != nil {
		fail(w, err)
		return
	}
	query := r.URL.Query()
	summary := ""
	summarisable := a.ai != nil && count(discussion.Replies) >= minComments
	if summarisable {
		summary, err = a.savedSummary(r.Context(), i, discussion)
		if err == nil && summary == "" && query.Get("summary") == "1" {
			summary, err = a.summarise(r.Context(), i, discussion)
		}
		if err != nil {
			log.Printf("Summary: %v", err)
		}
	}
	summaryFailed := err != nil
	query.Set("summary", "1")
	shown := []group{{Cards: cards([]item{i}, 1)}}
	if err := a.file(r.Context(), shown, noList); err != nil {
		fail(w, err)
		return
	}
	places, err := a.places(r, view{Source: i.Source}, "News", midnight(time.Now()))
	if err != nil {
		fail(w, err)
		return
	}
	a.render(w, "item.gohtml", map[string]any{
		"Comments": max(i.Comments, count(discussion.Replies)), "Failed": failed, "Item": shown[0].Cards[0], "Look": look, "Places": places, "Summarisable": summarisable, "Summarise": "?" + query.Encode(),
		"Summary": summary, "SummaryFailed": summaryFailed, "Thread": discussion, "Title": i.Headline(),
	})
}

// missing is the page for a thread that isn't held here.
func (a *app) missing(w http.ResponseWriter, r *http.Request, original string) {
	at := view{Source: "hn"}
	if r.PathValue("sub") != "" {
		at.Source = "reddit"
	}
	look, done := chooseLook(w, r, at, "thumbnails", "zoom")
	if done {
		return
	}
	places, err := a.places(r, view{}, "News", midnight(time.Now()))
	if err != nil {
		fail(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusNotFound)
	a.render(w, "missing.gohtml", map[string]any{"Look": look, "Original": original, "Places": places, "Title": "Not Found · Today"})
}

// Page is where the item's comments are shown here, at Hacker News's or Reddit's own address where
// they have one. It is "" when they can't be.
func (i item) Page() string {
	if id := i.Thread(); id != "" {
		return "/item?id=" + url.QueryEscape(id)
	} else if i.Source != "reddit" {
		return ""
	}
	if link, err := url.Parse(i.DiscussionURL); err == nil {
		if parts := strings.Split(link.Path, "/"); len(parts) > 4 && parts[1] == "r" && parts[3] == "comments" && parts[4] == i.ExternalID {
			return link.EscapedPath()
		}
	}
	return "/item/" + itoa(i.ID) // Posts on a profile, for one.
}

// Thread is the ID of the Hacker News thread that a story has, or that a saved link is, or "".
func (i item) Thread() string {
	switch i.Source {
	case "hn":
		return i.ExternalID
	case "feed", "link":
		return threadID(i.URL)
	}
	return ""
}

// sourceNames are what the source icons are called.
var sourceNames = map[string]string{"feed": "Feed", "hn": "Hacker News", "link": "Saved Link", "podcast": "Podcast", "reddit": "Reddit", "youtube": "YouTube"}

// Kind is the source whose icon the item has. A saved link, or a Karakeep entry that isn't an item,
// came from no feed, so it has its site's.
func (i item) Kind() string {
	site := "." + domain(i.URL)
	switch {
	case i.Source != "link" && (i.Source != "feed" || i.ID != 0):
		return i.Source
	case i.Thread() != "":
		return "hn"
	case i.Video() != "":
		return "youtube"
	case strings.HasPrefix(i.URL, episodeURL):
		return "podcast"
	case strings.HasSuffix(site, ".reddit.com") || strings.HasSuffix(site, ".redd.it"):
		return "reddit"
	}
	return "link"
}

// Headline is the item's title as shown here, without the site's name after a saved thread's.
func (i item) Headline() string {
	if i.Source != "hn" && i.Thread() != "" {
		return cmp.Or(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(i.Title), "| Hacker News")), i.Title)
	}
	return i.Title
}

// change sets one of an item's columns to the posted value.
func (a *app) change(column string, values map[string]any) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		value, ok := values[r.FormValue("value")]
		if !ok {
			http.Error(w, "Bad request", http.StatusBadRequest)
			return
		}
		i, err := a.posted(r)
		if err == nil {
			err = a.press(r.Context(), i.ID, column, value)
		}
		if err != nil {
			fail(w, err)
			return
		}
		changed(w, r, i.ID)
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
	return thousands(n) + " " + unit
}

func thousands(n int) string {
	digits := strconv.Itoa(n)
	for i := len(digits) - 3; i > 0 && digits[i-1] != '-'; i -= 3 {
		digits = digits[:i] + "," + digits[i:]
	}
	return digits
}

// capital is a setting's name or value as a label.
func capital(word string) string { return strings.ToUpper(word[:1]) + word[1:] }

func domain(address string) string {
	link, err := url.Parse(address)
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(link.Hostname(), "www.")
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
