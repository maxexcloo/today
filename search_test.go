package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

var cardTitle = regexp.MustCompile(`class="title"[^>]*>([^<]*)<`)

// find gives the titles on a search's page.
func (t listsTest) find(q, in string) []string {
	t.Helper()
	response := httptest.NewRecorder()
	t.app.handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/search?"+url.Values{"q": {q}, "in": {in}}.Encode(), nil))
	if response.Code != http.StatusOK {
		t.Fatalf("%q: got %d", q, response.Code)
	}
	var titles []string
	for _, found := range cardTitle.FindAllStringSubmatch(response.Body.String(), -1) {
		titles = append(titles, found[1])
	}
	return titles
}

func TestSearchFindsPartsOfWordsBestFirst(t *testing.T) {
	lists := testLists(t)
	now := time.Now()
	var items []item
	for n, i := range []item{
		{Source: "hn", Title: "Distrust and verify", URL: "https://www.news.example/1"},
		{Source: "hn", Title: "Rusty tools", URL: "https://b.example/2"},
		{Source: "hn", Title: "Learning Rust slowly", URL: "https://b.example/3"},
		{Source: "reddit", Title: "What’s new?", Section: "rust", URL: "https://reddit.example/r/rust/4", DiscussionURL: "https://reddit.example/r/rust/4"},
		{Source: "reddit", Title: "100% of C++ is_odd()", Section: "code", URL: "https://b.example/5"},
		{Source: "feed", Title: "Écoute OR NOT", Section: "A \"Quoted\" Feed", URL: "https://b.example/6"},
	} {
		i.ExternalID, i.At = "search"+itoa(int64(n)), now.Add(-time.Duration(n)*time.Hour)
		items = append(items, i)
	}
	if err := lists.app.store.save(t.Context(), items...); err != nil {
		t.Fatal(err)
	}
	for q, want := range map[string][]string{
		"rust":               {"Learning Rust slowly", "What’s new?", "Rusty tools", "Distrust and verify"},
		"SLOW rust":          {"Learning Rust slowly"},
		"r/rust":             {"What’s new?"},
		"what's":             {"What’s new?"},
		"news.example":       {"Distrust and verify"},
		"reddit.example":     nil,
		"100%":               {"100% of C++ is_odd()"},
		"c++":                {"100% of C++ is_odd()"},
		"_":                  {"100% of C++ is_odd()"},
		"écoute":             {"Écoute OR NOT"},
		"“quoted”":           {"Écoute OR NOT"},
		`rust" OR title:*`:   nil,
		`\`:                  nil,
		"'); DROP TABLE x--": nil,
		"\x00\xff":           nil,
		" ":                  nil,
	} {
		got := lists.find(q, "")
		for n := range got {
			got[n] = strings.ReplaceAll(got[n], "&#43;", "+")
		}
		if !slices.Equal(got, want) {
			t.Errorf("%q: got %q", q, got)
		}
	}
	lists.find(strings.Repeat("% ", 100_000), "")
}

func TestSearchIsNarrowedAndFindsListEntries(t *testing.T) {
	lists := testLists(t)
	lists.karakeep.bookmarks["away"] = "https://example.com/away"
	lists.karakeep.lists["mine"], lists.karakeep.lists["smart"] = []string{"away"}, []string{"away"}
	lists.youtube.entries["one"] = "away-video"
	lists.sync(false)
	if err := lists.app.store.bookmark(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	mine := lists.list("smart").ID
	for _, test := range []struct {
		q, in string
		want  []string
	}{
		{"away", "", []string{"away", "away-video"}},
		{"away", "youtube", []string{"away-video"}},
		{"away", "feed", nil},
		{"away", itoa(mine), []string{"away"}},
		{"a", "bookmarked", []string{"A story", "away"}},
		{"a", "hn", []string{"A story"}},
	} {
		got := lists.find(test.q, test.in)
		slices.Sort(got)
		if !slices.Equal(got, test.want) {
			t.Errorf("%q in %q: got %q", test.q, test.in, got)
		}
	}
	// Removing an entry shows here before it is sent.
	var id int64
	if err := lists.app.store.db.QueryRowContext(t.Context(), `SELECT id FROM lists WHERE service = 'youtube' AND title = 'mine'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if code := lists.post("/lists/"+itoa(id), url.Values{"remove": {"https://www.youtube.com/watch?v=away-video"}}); code != http.StatusSeeOther {
		t.Fatalf("got %d", code)
	}
	if got := lists.find("away-video", ""); got != nil {
		t.Errorf("got %q after removing it", got)
	}
}
