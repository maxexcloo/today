package web

import (
	"cmp"
	"context"
	"database/sql"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
)

const (
	allHackerNews = "hn-all" // The place to search that isn't held here.
	maxQuery      = 200
)

var straight = strings.NewReplacer("‘", "'", "’", "'", "“", `"`, "”", `"`)

// fold is text as searches compare it. Phones type curly quotes, and stories have either.
func fold(text string) string { return straight.Replace(strings.ToLower(text)) }

// fit is how well a word fits the text: 0 when it isn't there, 1 inside a word, 2 at the start of
// one and 3 as a whole one.
func fit(text, word string) int {
	best := 0
	for from := 0; ; {
		n := strings.Index(text[from:], word)
		if n < 0 {
			return best
		}
		start, end := from+n, from+n+len(word)
		before, size := utf8.DecodeLastRuneInString(text[:start])
		after, _ := utf8.DecodeRuneInString(text[end:])
		joined := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }
		switch {
		case size > 0 && joined(before):
			best = max(best, 1)
		case joined(after):
			best = max(best, 2)
		default:
			return 3
		}
		_, size = utf8.DecodeRuneInString(text[start:])
		from = start + size
	}
}

// match scores an item holding every word in its title, section or site, or gives 0. Titles count
// for most, then whole words and words together as typed.
func match(i store.Item, words []string) int {
	title, origin := fold(i.Title), i.Section
	if i.Source == "reddit" {
		origin = "r/" + origin
	}
	// Every video is on YouTube and every episode, book and film at one site, and a text post is only on Reddit.
	if site := store.Domain(i.URL); i.Source != "book" && i.Source != "podcast" && (story{i}).Kind() != "stremio" && i.Source != "youtube" && !(i.Source == "reddit" && site == store.Domain(i.DiscussionURL)) {
		origin += " " + site
	}
	origin = fold(origin)
	score := 0
	for _, word := range words {
		best := max(2*fit(title, word), 2*fit(origin, word)-1)
		if best < 1 {
			return 0
		}
		score += best
	}
	if len(words) > 1 && strings.Contains(title, strings.Join(words, " ")) {
		score += 3
	}
	return score
}

// search finds the items holding every word, best first and then newest, with entries of the lists
// that aren't items here. They are as Containing gives them, for Whole once some are chosen. It also gives what the
// lists hold, with those nested in them.
func (s *server) search(ctx context.Context, words []string, lists []store.List) ([]store.Item, map[store.Filing]bool, error) {
	found, err := s.store.Containing(ctx, words)
	if err != nil {
		return nil, nil, err
	}
	services, above := map[int64]string{}, map[int64][]int64{}
	for _, l := range lists {
		services[l.ID], above[l.ID] = l.Service, l.Above
	}
	filed := map[store.Filing]bool{}
	if s.registry.Has(integration.Karakeep) {
		services[0], above[0] = "karakeep", []int64{0} // All of Karakeep's bookmarks.
	}
	filings, err := s.store.Filings(ctx)
	if err != nil {
		return nil, nil, err
	}
	for _, f := range filings {
		for _, id := range above[f.List] {
			filed[store.Filing{List: id, URL: f.URL}] = true
		}
	}
	strays, err := s.store.Strays(ctx)
	if err != nil {
		return nil, nil, err
	}
	seen := map[string]bool{}
	for _, e := range strays {
		service := services[e.List]
		if !filed[e.Filing] || seen[service+e.URL] {
			continue
		}
		seen[service+e.URL] = true
		i := store.StartingAs(service)
		i.URL, i.Title, i.Section, i.At, i.Length = e.URL, e.Title, e.Section, e.At, e.Length
		found = append(found, i)
	}

	type scored struct {
		*store.Item
		score int
	}
	var ranked []scored
	for n := range found {
		if score := match(found[n], words); score > 0 {
			ranked = append(ranked, scored{&found[n], score})
		}
	}
	slices.SortStableFunc(ranked, func(x, y scored) int { return cmp.Or(cmp.Compare(y.score, x.score), y.At.Compare(x.At)) })
	best := make([]store.Item, len(ranked))
	for n, r := range ranked {
		best[n] = *r.Item
	}
	return best, filed, nil
}

// typedQuery is what was typed to search for, up to maxQuery long, and its words.
func typedQuery(text string) (q string, words []string) {
	typed := []rune(strings.TrimSpace(text))
	q = string(typed[:min(len(typed), maxQuery)])
	return q, strings.Fields(fold(q))
}

// searchScope is a place held here to search, and what found there is in it.
type searchScope struct {
	label, name string
	list        *store.List // Nil when it isn't a list.
	holds       func(store.Item) bool
}

// scopes are everything, each source, Saved and the lists, given what the lists hold.
func (s *server) scopes(lists []store.List, filed map[store.Filing]bool) []searchScope {
	in := func(l store.List, i store.Item) bool {
		return l.Service == i.Shelf() && filed[store.Filing{List: l.ID, URL: i.URL}]
	}
	scopes := []searchScope{{label: "All", holds: func(store.Item) bool { return true }}}
	for _, each := range s.registry.All() {
		m := each.Meta()
		if m.Source == "" {
			continue
		}
		// Karakeep's other entries came from no feed.
		scopes = append(scopes, searchScope{label: m.Label, name: m.Source, holds: func(i store.Item) bool {
			return (i.Source == m.Source || m.Source == "stremio" && i.Source == "trakt") && (i.ID != 0 || m.Source != "feed")
		}})
	}
	if s.registry.Has(integration.Karakeep) {
		scopes = append(scopes, searchScope{label: "Saved", name: "saved", holds: func(i store.Item) bool {
			return i.Bookmarked != 0 || i.Shelf() == "karakeep" && filed[store.Filing{List: 0, URL: i.URL}] || slices.ContainsFunc(lists, func(l store.List) bool {
				return l.Service == "karakeep" && in(l, i)
			})
		}})
	}
	for _, l := range lists {
		scopes = append(scopes, searchScope{l.Name(), itoa(l.ID), &l, func(i store.Item) bool { return in(l, i) }})
	}
	return scopes
}

// searchPage shows what matches q, in everything or only in a source, Saved or a list. Only
// choosing all of Hacker News sends q anywhere.
func (s *server) searchPage(w http.ResponseWriter, r *http.Request) {
	look, done := s.chooseLook(w, r, view{Source: "search"})
	if done {
		return
	}
	query := r.URL.Query()
	q, words := typedQuery(query.Get("q"))
	in := query.Get("in")
	v := view{In: in, Query: q, Sort: query.Get("sort"), Source: "search", Unread: query.Get("unread") == "1"}.known()
	if !v.Unread {
		query.Del("unread")
	}
	lists, err := s.lists(r.Context())
	if err != nil {
		fail(w, err)
		return
	}
	var found []store.Item
	var filed map[store.Filing]bool
	if len(words) > 0 {
		if found, filed, err = s.search(r.Context(), words, lists); err != nil {
			fail(w, err)
			return
		}
	}

	held := false // Whether anything matches here, read or not.
	var shown []store.Item
	known := in == allHackerNews
	// scope offers a place to search with how many matches it has, and shows them if it was chosen.
	scope := func(places []place, label, path, icon, name string, holds func(store.Item) bool) []place {
		matches := 0
		for _, i := range found {
			if holds(i) {
				held = held || name == in
				if v.Unread && i.Seen() {
					continue
				}
				matches++
				if name == in {
					shown = append(shown, i)
				}
			}
		}
		if name == in {
			known = true
		} else if matches == 0 && name != "" {
			return places
		}
		return append(places, place{option: option{label, v.With("in", name), name == in}, Count: matches, Path: path, Source: icon})
	}
	var sources, holders []place
	for _, each := range s.scopes(lists, filed) {
		switch {
		case each.list == nil:
			sources = scope(sources, each.label, "", "", each.name, each.holds)
		case len(each.list.Above) == 1 || each.name == in:
			holders = scope(holders, each.label, each.list.Name(), each.list.Service, each.name, each.holds)
		}
	}
	if !known {
		fail(w, sql.ErrNoRows)
		return
	}
	shown = v.order(shown)

	from, _ := strconv.Atoi(query.Get("from"))
	from = max(from, 0)
	further := len(shown) > from+pageSize
	if library, ok := integration.Find[integration.Library](s.registry, integration.HackerNews); ok && in == allHackerNews && q != "" {
		if shown, further, err = library.Search(r.Context(), q, from/pageSize, pageSize); err != nil {
			fail(w, err)
			return
		}
	} else if shown, err = s.store.Whole(r.Context(), shown[min(from, len(shown)):min(from+pageSize, len(shown))]); err != nil {
		fail(w, err)
		return
	}
	groups, _ := page([]group{{Cards: cards(shown, from+1)}}, 0)
	held = held && len(shown) == 0
	if err := s.file(r.Context(), groups, lists, store.NoList, false); err != nil {
		fail(w, err)
		return
	}
	more := ""
	if further {
		query.Set("from", strconv.Itoa(from+pageSize))
		more = "?" + query.Encode()
	}
	places, err := s.places(r, view{Source: "search", Unread: v.Unread}, "", store.Midnight(time.Now()))
	if err != nil {
		fail(w, err)
		return
	}
	title := "Search"
	if q != "" {
		title += ": " + q
	}
	sorts := choices{Name: "sort", Label: "Sort", Options: v.options("sort", v.Sort, v.sorts()...)}
	everywhere := v.options("in", in, "All of Hacker News", allHackerNews)
	s.render(w, "search.gohtml", map[string]any{
		"Bar":  barOf(sorts, choices{Name: "filter", Label: "Search In", Options: everywhere, Places: sources}, choices{Name: "filter", Label: "Lists", Places: holders}),
		"Edit": v.bulk(groups, lists, store.NoList), "Groups": groups, "Limit": maxQuery, "Look": look, "More": more, "Places": places, "Read": held && v.Unread, "Search": true, "Title": title + " · Today", "View": v,
	})
}
