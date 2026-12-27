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

var pages = template.Must(template.New("").Funcs(template.FuncMap{"ago": ago, "domain": domain, "plural": plural}).ParseFS(files, "templates/*.gohtml"))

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
		w.Header().Set("Content-Security-Policy", "default-src 'self'; form-action 'self' https://accounts.google.com; frame-ancestors 'none'; img-src 'self' https:")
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
	Source string // "" for everything, a source, or later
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

// row is an item in a list, numbered, under a heading when it starts a day.
type row struct {
	item
	Heading string
	Number  int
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

func (a *app) today(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	v := view{query.Get("day"), query.Get("sort"), query.Get("source"), query.Get("top"), query.Get("unread") == "1"}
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

	var rows []row
	older := ""
	if v.Source == "later" {
		items, err := a.store.items(r.Context(), "watch = 'later'")
		if err != nil {
			fail(w, err)
			return
		}
		for n, i := range items {
			rows = append(rows, row{item: i, Number: n + 1})
		}
	} else {
		for n := range 2 {
			start := last.AddDate(0, 0, -n)
			items, err := a.store.items(r.Context(), "at >= ? AND at < ?", start.Unix(), start.AddDate(0, 0, 1).Unix())
			if err != nil {
				fail(w, err)
				return
			}
			heading := start.Format("Monday, 2 January")
			items = v.choose(items)
			if a.ai != nil {
				sink(items)
			}
			for n, i := range items {
				rows = append(rows, row{i, heading, n + 1})
				heading = ""
			}
		}
		older = v.With("day", last.AddDate(0, 0, -2).Format(time.DateOnly))
	}
	page, _ := strconv.Atoi(query.Get("p"))
	first := min(max(page-1, 0)*pageSize, len(rows))
	more := older
	if first+pageSize < len(rows) {
		query.Set("p", strconv.Itoa(max(page, 1)+1))
		more = "/?" + query.Encode()
	}
	rows = rows[first:min(first+pageSize, len(rows))]

	sources := []string{"all", "", "hacker news", "hn", "reddit", "reddit", "youtube", "youtube"}
	if a.miniflux != nil {
		sources = append(sources, "feeds", "feed")
	}
	sources = append(sources, "watch later", "later")
	a.mu.Lock()
	var status []sourceStatus
	for _, s := range a.status {
		status = append(status, s)
	}
	a.mu.Unlock()
	slices.SortFunc(status, func(x, y sourceStatus) int { return cmp.Compare(x.Name, y.Name) })
	render(w, "today.gohtml", map[string]any{
		"Connect": a.youtube != nil && !a.youtube.connected(r.Context()),
		"More":    more,
		"Rows":    rows,
		"Sorts":   v.options("sort", v.Sort, "newest", "", "highest", "top"),
		"Sources": v.options("source", v.Source, sources...),
		"Status":  status,
		"Tops":    v.options("top", v.Top, "all", "", "top 10", "10", "top 20", "20", "top 50%", "half"),
		"View":    v,
	})
}

// choose filters and sorts a day's items. Sources score differently, so each is ranked within
// itself: Top 10 keeps ten from each, and Highest compares their positions. Items without
// points, such as videos, always stay and sort in the middle.
func (v view) choose(items []item) []item {
	ranked := map[string][]item{}
	for _, i := range items {
		if i.Points > 0 {
			ranked[i.Source] = append(ranked[i.Source], i)
		}
	}
	position := map[int64]float64{}
	keep := map[int64]bool{}
	for _, group := range ranked {
		slices.SortStableFunc(group, func(x, y item) int { return cmp.Compare(y.Points, x.Points) })
		limit := len(group)
		switch v.Top {
		case "10", "20":
			limit, _ = strconv.Atoi(v.Top)
		case "half":
			limit = (len(group) + 1) / 2
		}
		for n, i := range group {
			position[i.ID] = float64(n) / float64(len(group))
			keep[i.ID] = n < limit
		}
	}
	var chosen []item
	for _, i := range items {
		if i.Points <= 0 {
			position[i.ID], keep[i.ID] = 0.5, i.Source != "hn" && i.Source != "reddit" || v.Top == ""
		}
		if keep[i.ID] && (v.Source == "" || v.Source == i.Source) && !(v.Unread && i.Read) {
			chosen = append(chosen, i)
		}
	}
	if v.Sort == "top" {
		slices.SortStableFunc(chosen, func(x, y item) int { return cmp.Compare(position[x.ID], position[y.ID]) })
	}
	return chosen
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
			"Failed": failed, "Row": row{item: i}, "Summarisable": summarisable, "Summary": summary, "SummaryFailed": err != nil, "Thread": discussion,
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
	unit, n := "day", int(d.Hours()/24)
	switch {
	case d < time.Hour:
		unit, n = "minute", max(1, int(d.Minutes()))
	case d < 24*time.Hour:
		unit, n = "hour", int(d.Hours())
	}
	return plural(n, unit) + " ago"
}

func plural(n int, unit string) string {
	if n != 1 {
		unit += "s"
	}
	return fmt.Sprintf("%d %s", n, unit)
}

func domain(address string) string {
	link, err := url.Parse(address)
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(link.Hostname(), "www.")
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
