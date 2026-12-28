package web_test

import (
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/store"
	"github.com/maxexcloo/today/internal/web"
)

func TestSearchFindsPartsOfWordsBestFirst(t *testing.T) {
	l := apptest.WithLists(t)
	now := time.Now()
	var items []store.Item
	for n, i := range []store.Item{
		{Source: "hn", Title: "Distrust and verify", URL: "https://www.news.example/1"},
		{Source: "hn", Title: "Rusty tools", URL: "https://b.example/2"},
		{Source: "hn", Title: "Learning Rust slowly", URL: "https://b.example/3"},
		{Source: "reddit", Title: "What’s new?", Section: "rust", URL: "https://reddit.example/r/rust/4", DiscussionURL: "https://reddit.example/r/rust/4"},
		{Source: "reddit", Title: "100% of C++ is_odd()", Section: "code", URL: "https://b.example/5"},
		{Source: "feed", Title: "Écoute OR NOT", Section: "A \"Quoted\" Feed", URL: "https://b.example/6"},
	} {
		i.ExternalID, i.At = "search"+apptest.Itoa(int64(n)), now.Add(-time.Duration(n)*time.Hour)
		items = append(items, i)
	}
	if err := l.Store.Save(t.Context(), items...); err != nil {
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
		got := l.Find(q, "")
		for n := range got {
			got[n] = strings.ReplaceAll(got[n], "&#43;", "+")
		}
		if !slices.Equal(got, want) {
			t.Errorf("%q: got %q", q, got)
		}
	}
	l.Find(strings.Repeat("% ", 100_000), "")
}

func TestSearchIsNarrowedAndFindsListEntries(t *testing.T) {
	l := apptest.WithLists(t)
	l.Karakeep.Bookmarks["away"] = "https://example.com/away"
	l.Karakeep.Lists["mine"], l.Karakeep.Lists["smart"] = []string{"away"}, []string{"away"}
	l.YouTube.Entries["one"] = "away-video"
	l.Sync(false)
	l.Mark("1")
	mine := l.List("smart").ID
	for _, test := range []struct {
		q, in string
		want  []string
	}{
		{"away", "", []string{"away", "away-video"}},
		{"away", "youtube", []string{"away-video"}},
		{"away", "feed", nil},
		{"away", apptest.Itoa(mine), []string{"away"}},
		{"a", "saved", []string{"A story", "away"}},
		{"a", "hn", []string{"A story"}},
	} {
		got := l.Find(test.q, test.in)
		slices.Sort(got)
		if !slices.Equal(got, test.want) {
			t.Errorf("%q in %q: got %q", test.q, test.in, got)
		}
	}
	// Removing an entry shows here before it is sent.
	var id int64
	if err := l.DB.QueryRowContext(t.Context(), `SELECT id FROM lists WHERE service = 'youtube' AND title = 'mine'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if code := l.Post("/item/0/lists", url.Values{"remove": {apptest.Itoa(id)}, "source": {"youtube"}, "url": {"https://www.youtube.com/watch?v=away-video"}}); code != http.StatusSeeOther {
		t.Fatalf("got %d", code)
	}
	if got := l.Find("away-video", apptest.Itoa(id)); got != nil {
		t.Errorf("got %q after removing it", got)
	}
}

func TestStoriesLinkToMoreFromTheSameOrigin(t *testing.T) {
	l := apptest.WithLists(t)
	for n, test := range []struct {
		store.Item
		want string
	}{
		{store.Item{Source: "reddit", Section: "Made_Up", URL: "https://b.example/1"}, "/r/Made_Up"},
		{store.Item{Source: "hn", URL: "https://www.news.example/2"}, "/search?in=hn&q=news.example"},
		{store.Item{Source: "youtube", Section: `İnk & Co’s "50%_C++" #1`, URL: "https://www.youtube.com/watch?v=3"}, "/search?in=youtube&q=%C4%B0nk+%26+Co%E2%80%99s+%2250%25_C%2B%2B%22+%231"},
		{store.Item{Source: "feed", Section: "A Feed <of> Things", URL: "https://b.example/4"}, "/search?in=feed&q=A+Feed+%3Cof%3E+Things"},
		{store.Item{Source: "link", Section: "saved.example", URL: "https://saved.example/5"}, "/search?in=saved&q=saved.example"},
		{store.Item{Source: "youtube", URL: "https://www.youtube.com/watch?v=6"}, ""},
	} {
		test.ExternalID, test.Title, test.At = "from"+apptest.Itoa(int64(n)), "Story", time.Now()
		i, err := l.Store.Keep(t.Context(), test.Item)
		if err != nil {
			t.Fatal(err)
		}
		if code := l.Post("/item/"+apptest.Itoa(i.ID)+"/save", url.Values{"value": {"1"}}); code != http.StatusSeeOther {
			t.Fatalf("got %d", code)
		}
		if web.Origin(i) != test.want {
			t.Errorf("got %q, not %q", web.Origin(i), test.want)
		}
		if test.want == "" {
			continue
		}
		response := httptest.NewRecorder()
		l.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, test.want, nil))
		if page := html.UnescapeString(response.Body.String()); !strings.Contains(page, `id="`+apptest.Itoa(i.ID)+`"`) || !strings.Contains(page, `<b><a href="`+test.want+`">`) {
			t.Errorf("%s doesn't show its own story and link", test.want)
		}
	}
}
