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
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

//go:embed static templates
var files embed.FS

var pages = template.Must(template.New("").Funcs(template.FuncMap{"ago": ago, "domain": domain, "plural": plural, "short": short}).ParseFS(files, "templates/*.gohtml"))

func (a *app) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", a.today)
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "ok") })
	mux.HandleFunc("GET /item/{id}", a.discussion(false))
	mux.HandleFunc("POST /item/{id}/rating", a.change("rating", map[string]any{"-1": -1, "0": 0, "1": 1}))
	mux.HandleFunc("POST /item/{id}/read", a.change("read", map[string]any{"1": 1}))
	mux.HandleFunc("POST /item/{id}/watch", a.change("watch", map[string]any{"": "", "later": "later", "watched": "watched"}))
	if a.ai != nil {
		mux.HandleFunc("GET /item/{id}/summary", a.discussion(true))
	}
	mux.Handle("GET /static/", http.FileServerFS(files))
	if a.youtube != nil {
		mux.HandleFunc("POST /youtube/connect", a.youtube.connect)
		mux.HandleFunc("GET /youtube/callback", a.youtube.callback)
	}
	protected := http.NewCrossOriginProtection().Handler(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; form-action 'self' https://accounts.google.com; frame-ancestors 'none'; img-src 'self' https: "+a.redlib.public)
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
	Sort   string // "" for newest or top
	Source string // A source, or later
	Top    string // "" for everything, 10, 20 or half
	Unread bool
}

const pageSize = 100

// With is this view's address with one choice changed, back at today.
func (v view) With(name, value string) string {
	query := url.Values{}
	set := func(name, value string) {
		if value != "" {
			query.Set(name, value)
		}
	}
	set("sort", v.Sort)
	set("source", v.Source)
	set("top", v.Top)
	if v.Unread {
		set("unread", "1")
	}
	query.Del(name)
	set(name, value)
	return "/?" + query.Encode()
}

// card is an item in a list, numbered within its day, or alone above its comments without one.
type card struct {
	item
	Number int
}

// group is a run of a day's cards, under a heading when it is the day's first on the page.
type group struct {
	Heading, day string
	Unlikely     bool
	Cards        []card
}

type option struct {
	Label, URL string
	Current    bool
}

func (v view) options(name, current string, choices ...string) []option {
	var options []option
	for n := 0; n < len(choices); n += 2 {
		options = append(options, option{choices[n], v.With(name, choices[n+1]), choices[n+1] == current})
	}
	return options
}

func (a *app) sources(v view) []option {
	sources := []string{"Hacker News", "hn", "Reddit", "reddit", "YouTube", "youtube"}
	if a.miniflux != nil {
		sources = append(sources, "Feeds", "feed")
	}
	return v.options("source", v.Source, append(sources, "Watch Later", "later")...)
}

func (a *app) today(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	if chosen := query.Get("view"); chosen == "cards" || chosen == "list" {
		http.SetCookie(w, &http.Cookie{Name: "view", Value: chosen, Path: "/", MaxAge: 365 * 24 * 60 * 60, HttpOnly: true, SameSite: http.SameSiteLaxMode})
		query.Del("view")
		http.Redirect(w, r, "/?"+query.Encode(), http.StatusSeeOther)
		return
	}
	layout := "cards"
	if cookie, err := r.Cookie("view"); err == nil && cookie.Value == "list" {
		layout = "list"
	}
	v := view{query.Get("day"), query.Get("sort"), cmp.Or(query.Get("source"), "hn"), query.Get("top"), query.Get("unread") == "1"}
	now := time.Now()
	last := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	if v.Day != "" {
		parsed, err := time.ParseInLocation(time.DateOnly, v.Day, time.Local)
		if err != nil {
			http.Error(w, "Choose a day such as 2026-01-31", http.StatusBadRequest)
			return
		}
		last = parsed
	}

	var groups []group
	older := ""
	if v.Source == "later" {
		items, err := a.store.items(r.Context(), "watch = 'later'")
		if err != nil {
			fail(w, err)
			return
		}
		groups = append(groups, group{Cards: cards(items, 1)})
	} else {
		for n := range 2 {
			start := last.AddDate(0, 0, -n)
			items, err := a.store.items(r.Context(), "source = ? AND at >= ? AND at < ?", v.Source, start.Unix(), start.AddDate(0, 0, 1).Unix())
			if err != nil {
				fail(w, err)
				return
			}
			day := start.Format("Monday, 2 January")
			likely, unlikely := v.choose(items), []item(nil)
			if a.ai != nil {
				likely, unlikely = sink(likely)
			}
			groups = append(groups, group{day: day, Cards: cards(likely, 1)}, group{day: day, Unlikely: true, Cards: cards(unlikely, len(likely)+1)})
		}
		older = v.With("day", last.AddDate(0, 0, -2).Format(time.DateOnly))
	}
	p, _ := strconv.Atoi(query.Get("p"))
	groups, further := page(groups, max(p-1, 0)*pageSize)
	more := older
	if further {
		query.Set("p", strconv.Itoa(max(p, 1)+1))
		more = "/?" + query.Encode()
	}

	// Changing the layout keeps the day and page.
	var layouts []option
	for _, choice := range [][2]string{{"Cards", "cards"}, {"List", "list"}} {
		same := r.URL.Query()
		same.Set("view", choice[1])
		layouts = append(layouts, option{choice[0], "/?" + same.Encode(), choice[1] == layout})
	}
	a.mu.Lock()
	var status []sourceStatus
	for _, s := range a.status {
		status = append(status, s)
	}
	a.mu.Unlock()
	slices.SortFunc(status, func(x, y sourceStatus) int { return cmp.Compare(x.Name, y.Name) })
	render(w, "today.gohtml", map[string]any{
		"Connect": (v.Source == "youtube" || v.Source == "later") && a.youtube != nil && !a.youtube.connected(r.Context()),
		"Groups":  groups,
		"Layout":  layout,
		"Layouts": layouts,
		"More":    more,
		"Sorts":   v.options("sort", v.Sort, "Newest", "", "Highest", "top"),
		"Sources": a.sources(v),
		"Status":  status,
		"Tops":    v.options("top", v.Top, "Everything", "", "Top 10", "10", "Top 20", "20", "Top 50%", "half"),
		"View":    v,
	})
}

func cards(items []item, first int) []card {
	var cards []card
	for n, i := range items {
		cards = append(cards, card{i, first + n})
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

// choose filters and sorts a day's items from one source, given newest first.
func (v view) choose(items []item) []item {
	ranked := slices.Clone(items)
	slices.SortStableFunc(ranked, func(x, y item) int { return cmp.Compare(y.Points, x.Points) })
	if v.Top != "" && v.Scored() {
		ranked = slices.DeleteFunc(ranked, func(i item) bool { return i.Points <= 0 })
		limit := len(ranked)
		switch v.Top {
		case "10", "20":
			limit, _ = strconv.Atoi(v.Top)
		case "half":
			limit = (limit + 1) / 2
		}
		ranked = ranked[:min(limit, len(ranked))]
	}
	if v.Sort != "top" {
		slices.SortFunc(ranked, func(x, y item) int { return cmp.Or(y.At.Compare(x.At), cmp.Compare(y.ID, x.ID)) })
	}
	return slices.DeleteFunc(ranked, func(i item) bool { return v.Unread && i.Read })
}

// discussion shows an item's comments with any summary held, making one first when asked to.
func (a *app) discussion(summarise bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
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
		if err := a.store.exec(r.Context(), `UPDATE items SET read = 1 WHERE id = ?`, id); err != nil {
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
		render(w, "item.gohtml", map[string]any{
			"Card": card{item: i}, "Failed": failed, "Sources": a.sources(view{Source: i.Source}), "Summarisable": summarisable, "Summary": summary, "SummaryFailed": err != nil, "Thread": discussion,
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
		i, err := a.store.item(r.Context(), id)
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
		if column == "read" && (i.Source == "feed" || i.Source == "youtube") && a.miniflux != nil {
			entry, _ := strconv.ParseInt(i.ExternalID, 10, 64)
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				if err := a.miniflux.call(ctx, http.MethodPut, "/entries", map[string]any{"entry_ids": []int64{entry}, "status": "read"}, nil); err != nil {
					log.Printf("Mark read in Miniflux: %v", err)
				}
			}()
		}
		// The page's script changes the button itself; without it, go back to the same row.
		if r.Header.Get("Sec-Fetch-Dest") == "empty" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		back := "/"
		if from, err := url.Parse(r.Referer()); err == nil && from.Host == r.Host {
			back = from.RequestURI()
		}
		http.Redirect(w, r, back+"#"+itoa(id), http.StatusSeeOther)
	}
}

func render(w http.ResponseWriter, name string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := pages.ExecuteTemplate(w, name, data); err != nil {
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
	}
	return plural(n, unit) + " Ago"
}

func plural(n int, unit string) string {
	if n != 1 {
		unit += "s"
	}
	return fmt.Sprintf("%d %s", n, unit)
}

// short is a count in the space beside a story, such as 5.2k.
func short(n int) string {
	if n < 1000 {
		return strconv.Itoa(n)
	}
	return fmt.Sprintf("%.1fk", float64(n)/1000)
}

func domain(address string) string {
	link, err := url.Parse(address)
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(link.Hostname(), "www.")
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
