package main

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	allHackerNews = "hn-all" // The place to search that isn't held here.
	maxQuery      = 200
)

// fold is text as searches compare it. Phones type curly quotes, and stories have either.
func fold(text string) string {
	return strings.NewReplacer("‘", "'", "’", "'", "“", `"`, "”", `"`).Replace(strings.ToLower(text))
}

// Origin is a search here for more from the item's site, channel or feed, or its subreddit's page. It
// is "" when there is none, as for a Hacker News story that isn't stored.
func (i item) Origin() string {
	name, in := i.Section, i.Source
	switch {
	case i.Source == "reddit" && name != "":
		return view{Source: "reddit", Sub: name}.address()
	case i.Source == "hn" && i.ID != 0:
		name = domain(i.URL)
	case i.Source == "link" || i.Source == "feed" && i.ID == 0:
		in = "bookmarked"
	}
	if name == "" {
		return ""
	}
	return "/search?" + url.Values{"in": {in}, "q": {name}}.Encode()
}

// pattern is a LIKE pattern for anything that may hold the word, which match then decides. LIKE
// ignores case only in ASCII, so other letters, quotes and i, which İ folds to, stand for any
// character.
func pattern(word string) string {
	var b strings.Builder
	for _, r := range word {
		switch {
		case r >= utf8.RuneSelf || strings.ContainsRune(`'"i`, r):
			b.WriteByte('_')
		case strings.ContainsRune(`%_\`, r):
			b.WriteByte('\\')
			fallthrough
		default:
			b.WriteRune(r)
		}
	}
	return "%" + b.String() + "%"
}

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
func match(i item, words []string) int {
	title, origin := fold(i.Title), i.Section
	if i.Source == "reddit" {
		origin = "r/" + origin
	}
	// Every video is on YouTube, and a text post is only on Reddit.
	if site := domain(i.URL); i.Source != "youtube" && !(i.Source == "reddit" && site == domain(i.DiscussionURL)) {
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

// filing is an address in a list.
type filing struct {
	list int64
	url  string
}

// search finds the items holding every word, best first and then newest, with entries of the lists
// that aren't items here. It also gives what the lists hold, with those nested in them.
func (a *app) search(ctx context.Context, words []string, lists []list) ([]item, map[filing]bool, error) {
	var patterns []any
	for _, word := range words {
		patterns = append(patterns, pattern(word))
	}
	found, err := a.store.items(ctx, `TRUE`+strings.Repeat(` AND title || ' r/' || section || ' ' || url LIKE ? ESCAPE '\'`, len(words)), patterns...)
	if err != nil {
		return nil, nil, err
	}

	services, above := map[int64]string{}, map[int64][]int64{}
	for _, l := range lists {
		services[l.ID], above[l.ID] = l.Service, l.Above
	}
	filed := map[filing]bool{}
	if a.karakeep != nil {
		services[0], above[0] = "karakeep", []int64{0} // All of Karakeep's bookmarks.
	}
	rows, err := a.store.db.QueryContext(ctx, `SELECT list_id, url FROM `+held+` UNION ALL SELECT 0, url FROM `+stillKept)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var f filing
		if err := rows.Scan(&f.list, &f.url); err != nil {
			return nil, nil, err
		}
		for _, id := range above[f.list] {
			filed[filing{id, f.url}] = true
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}

	// Joining these to the ones above would take seconds, as entries have no index by address.
	entries, err := a.store.db.QueryContext(ctx, `SELECT list_id, url, title, section, at FROM (SELECT list_id, url, entries.title, section, at, service FROM entries JOIN lists ON lists.id = list_id
		UNION ALL SELECT 0, url, title, section, at, 'karakeep' FROM `+stillKept+`)
		WHERE CASE service WHEN 'youtube' THEN url NOT IN (SELECT url FROM items WHERE source = 'youtube') ELSE url NOT IN (SELECT url FROM items WHERE source != 'youtube') END`)
	if err != nil {
		return nil, nil, err
	}
	defer entries.Close()
	seen := map[string]bool{}
	for entries.Next() {
		var f filing
		var at int64
		i := item{Source: "feed"}
		if err := entries.Scan(&f.list, &f.url, &i.Title, &i.Section, &at); err != nil {
			return nil, nil, err
		}
		service := services[f.list]
		if service == "youtube" {
			i.Source = "youtube"
		}
		if i.URL, i.At = f.url, time.Unix(at, 0); filed[f] && !seen[service+f.url] {
			seen[service+f.url] = true
			found = append(found, i)
		}
	}
	if err := entries.Err(); err != nil {
		return nil, nil, err
	}

	type scored struct {
		item
		score int
	}
	var ranked []scored
	for _, i := range found {
		if score := match(i, words); score > 0 {
			ranked = append(ranked, scored{i, score})
		}
	}
	slices.SortStableFunc(ranked, func(x, y scored) int { return cmp.Or(cmp.Compare(y.score, x.score), y.At.Compare(x.At)) })
	found = nil
	for _, s := range ranked {
		found = append(found, s.item)
	}
	return found, filed, nil
}

// searchHackerNews finds a page of stories on all of Hacker News, and whether more follow. They
// aren't stored, so ones that aren't items here have no ID.
func (a *app) searchHackerNews(ctx context.Context, q string, from int) ([]item, bool, error) {
	var found struct {
		Hits []struct {
			CreatedAt   time.Time `json:"created_at"`
			NumComments int       `json:"num_comments"`
			ObjectID    string
			Points      int
			Title, URL  string
		}
		NbPages int
	}
	number := from / pageSize
	query := url.Values{"hitsPerPage": {strconv.Itoa(pageSize)}, "page": {strconv.Itoa(number)}, "query": {q}, "tags": {"story"}}
	if err := getJSON(ctx, a.client, "https://hn.algolia.com/api/v1/search?"+query.Encode(), &found); err != nil {
		return nil, false, err
	}
	var ids []string
	for _, hit := range found.Hits {
		ids = append(ids, hit.ObjectID)
	}
	encoded, err := json.Marshal(ids)
	if err != nil {
		return nil, false, err
	}
	stored, err := a.store.items(ctx, "source = 'hn' AND external_id IN (SELECT value FROM json_each(?))", string(encoded))
	if err != nil {
		return nil, false, err
	}
	var items []item
	for _, hit := range found.Hits {
		if n := slices.IndexFunc(stored, func(i item) bool { return i.ExternalID == hit.ObjectID }); n >= 0 {
			items = append(items, stored[n])
			continue
		}
		thread := hackerNewsThread + hit.ObjectID
		items = append(items, item{
			Source: "hn", ExternalID: hit.ObjectID, Title: hit.Title, URL: cmp.Or(hit.URL, thread), DiscussionURL: thread,
			Points: hit.Points, Comments: hit.NumComments, At: hit.CreatedAt,
		})
	}
	return items, number+1 < found.NbPages, nil
}

// searchPage shows what matches q, in everything or only in a source, Bookmarked or a list. Only
// choosing all of Hacker News sends q anywhere.
func (a *app) searchPage(w http.ResponseWriter, r *http.Request) {
	if chooseLayout(w, r) {
		return
	}
	query := r.URL.Query()
	typed := []rune(strings.TrimSpace(query.Get("q")))
	q, in := string(typed[:min(len(typed), maxQuery)]), query.Get("in")
	lists, err := a.lists(r.Context())
	if err != nil {
		fail(w, err)
		return
	}
	var found []item
	var filed map[filing]bool
	words := strings.Fields(fold(q))
	if len(words) > 0 {
		if found, filed, err = a.search(r.Context(), words, lists); err != nil {
			fail(w, err)
			return
		}
	}

	var shown []item
	known := in == allHackerNews
	// scope offers a place to search with how many matches it has, and shows them if it was chosen.
	scope := func(places []place, label, path, name string, holds func(item) bool) []place {
		matches := slices.DeleteFunc(slices.Clone(found), func(i item) bool { return !holds(i) })
		if name == in {
			shown, known = matches, true
		} else if len(matches) == 0 && name != "" {
			return places
		}
		link := url.Values{"q": {q}}
		if name != "" {
			link.Set("in", name)
		}
		return append(places, place{option: option{label, "/search?" + link.Encode(), name == in}, Count: len(matches), Path: path})
	}
	sources := scope(nil, "Everything", "", "", func(item) bool { return true })
	for _, s := range [][2]string{{"Hacker News", "hn"}, {"Reddit", "reddit"}, {"YouTube", "youtube"}, {"Feeds", "feed"}} {
		// Karakeep's other entries came from no feed.
		sources = scope(sources, s[0], "", s[1], func(i item) bool { return i.Source == s[1] && (i.ID != 0 || s[1] != "feed") })
	}
	if a.karakeep != nil {
		sources = scope(sources, "Bookmarked", "", "bookmarked", func(i item) bool {
			return i.Bookmarked != 0 || i.Shelf() == "karakeep" && filed[filing{0, i.URL}] || slices.ContainsFunc(lists, func(l list) bool {
				return l.Service == "karakeep" && l.Service == i.Shelf() && filed[filing{l.ID, i.URL}]
			})
		})
	}
	var holders []place
	var chosen int64
	for _, l := range lists {
		if len(l.Above) > 1 && itoa(l.ID) != in {
			continue
		}
		holders = scope(holders, l.Label, l.Name(), itoa(l.ID), func(i item) bool { return i.Shelf() == l.Service && filed[filing{l.ID, i.URL}] })
		if itoa(l.ID) == in {
			chosen = l.ID
		}
	}
	if !known {
		fail(w, sql.ErrNoRows)
		return
	}

	results := cards(shown, 1)
	for n := range results {
		if results[n].ID == 0 {
			results[n].List = chosen
		}
	}
	from, _ := strconv.Atoi(query.Get("from"))
	from = max(from, 0)
	groups, further := page([]group{{Cards: results}}, from)
	if in == allHackerNews && q != "" {
		if shown, further, err = a.searchHackerNews(r.Context(), q, from); err != nil {
			fail(w, err)
			return
		}
		groups, _ = page([]group{{Cards: cards(shown, from+1)}}, 0)
	}
	if err := a.file(r.Context(), groups, 0); err != nil {
		fail(w, err)
		return
	}
	more := ""
	if further {
		query.Set("from", strconv.Itoa(from+pageSize))
		more = "?" + query.Encode()
	}
	places, err := a.places(r, view{Source: "search"}, midnight(time.Now()), listPlaces(lists, "youtube", view{}))
	if err != nil {
		fail(w, err)
		return
	}
	title := "Search"
	if q != "" {
		title += ": " + q
	}
	a.render(w, "search.gohtml", map[string]any{
		"Everywhere": option{"All of Hacker News", "/search?" + url.Values{"in": {allHackerNews}, "q": {q}}.Encode(), in == allHackerNews},
		"Groups":     groups, "Holders": holders, "In": in, "Layout": layout(r), "Limit": maxQuery, "More": more, "Other": otherLayout(r),
		"Places": places, "Query": q, "Search": true, "Sources": sources, "Title": title + " · Today",
	})
}
