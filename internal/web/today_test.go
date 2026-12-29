package web_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/store"
)

var shownArticle = regexp.MustCompile(`<article id="(\d+)"|(Less Likely)`)

var sortLinks = regexp.MustCompile(`<a href="([^"]*)" (aria-current="true")?>(For You|Newest|Balanced|Most Points|Shortest)</a>`)

// Pressing anything on a story leaves it and the rest where they were.
func TestPressesMoveNothing(t *testing.T) {
	l := apptest.New(t)
	l.SetModel("http://127.0.0.1:1")
	for n := range 12 {
		for _, source := range []string{"hn", "reddit"} {
			if err := l.Store.Save(t.Context(), store.Item{Source: source, ExternalID: fmt.Sprint(n), Title: "A story", URL: fmt.Sprintf("https://%s.example/%d", source, n), Section: []string{"one", "two"}[n%2], Points: n * 7 % 12, At: store.Midnight(time.Now())}); err != nil {
				t.Fatal(err)
			}
		}
	}
	// Three are left unscored.
	if err := l.Exec(t.Context(), `INSERT INTO scores SELECT id, id * 37 % 101 FROM items WHERE id % 8 != 0`); err != nil {
		t.Fatal(err)
	}
	handler := l.Handler()
	shown := func(path string) (order []string) {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		for _, found := range shownArticle.FindAllStringSubmatch(response.Body.String(), -1) {
			order = append(order, found[1]+found[2])
		}
		return order
	}
	paths := []string{"/hn", "/hn?sort=new", "/reddit", "/r/one", "/reddit?sort=balanced"}
	before := map[string][]string{}
	for _, path := range paths {
		if before[path] = shown(path); !slices.Contains(before[path], "Less Likely") {
			t.Fatalf("%s: got %v", path, before[path])
		}
	}
	hidden := shown("/reddit?unread=1")
	for id := 1; id <= 24; id++ {
		for _, press := range []string{`UPDATE items SET read = 1 WHERE id = ?`, `UPDATE items SET rating = 1 WHERE id = ?`, `UPDATE items SET rating = -1, watch = 'later' WHERE id = ?`,
			`INSERT INTO bookmarks (item_id, wanted, at) VALUES (?, 1, 1)`} {
			if err := l.Exec(t.Context(), press, id); err != nil {
				t.Fatal(err)
			}
		}
		if id%6 != 0 {
			continue
		}
		for _, path := range paths {
			if got := shown(path); !slices.Equal(got, before[path]) {
				t.Errorf("%s after %d: got %v, want %v", path, id, got, before[path])
			}
		}
		// With read ones hidden, the rest keep their order.
		want := slices.DeleteFunc(slices.Clone(hidden), func(shown string) bool {
			n, err := strconv.Atoi(shown)
			return err == nil && n <= id
		})
		got := shown("/reddit?unread=1")
		unmarked := func(shown string) bool { return shown == "Less Likely" }
		if !slices.Equal(slices.DeleteFunc(got, unmarked), slices.DeleteFunc(want, unmarked)) {
			t.Errorf("unread after %d: got %v, want %v", id, got, want)
		}
	}
}

func TestForYouIsFirstOnlyWithAModel(t *testing.T) {
	l := apptest.New(t)
	l.SetModel("http://127.0.0.1:1")
	without := apptest.New(t)
	for _, test := range []struct{ path, with, without string }{
		{"/hn", "[For You /hn] Newest /hn?sort=new Most Points /hn?sort=top", "[Newest /hn] Most Points /hn?sort=top"},
		{"/hn?sort=new", "For You /hn [Newest /hn?sort=new] Most Points /hn?sort=top", "[Newest /hn] Most Points /hn?sort=top"},
		{"/youtube", "[For You /youtube] Newest /youtube?sort=new Balanced /youtube?sort=balanced Shortest /youtube?sort=short", "[Newest /youtube] Balanced /youtube?sort=balanced Shortest /youtube?sort=short"},
		{"/youtube?sort=new", "For You /youtube [Newest /youtube?sort=new] Balanced /youtube?sort=balanced Shortest /youtube?sort=short", "[Newest /youtube] Balanced /youtube?sort=balanced Shortest /youtube?sort=short"},
		{"/feeds", "[For You /feeds] Newest /feeds?sort=new Balanced /feeds?sort=balanced", "[Newest /feeds] Balanced /feeds?sort=balanced"},
		{"/reddit", "[For You /reddit] Balanced /reddit?sort=balanced Most Points /reddit?sort=top Newest /reddit?sort=new", "[Balanced /reddit] Most Points /reddit?sort=top Newest /reddit?sort=new"},
		{"/reddit?sort=balanced", "For You /reddit [Balanced /reddit?sort=balanced] Most Points /reddit?sort=top Newest /reddit?sort=new", "[Balanced /reddit] Most Points /reddit?sort=top Newest /reddit?sort=new"},
		{"/reddit?sort=balanced&t=year", "[Balanced /reddit?t=year] Most Points /reddit?sort=top&t=year Newest /reddit?sort=new&t=year", "[Balanced /reddit?t=year] Most Points /reddit?sort=top&t=year Newest /reddit?sort=new&t=year"},
		{"/r/x", "[For You /r/x] Most Points /r/x/top Newest /r/x/new", "[Most Points /r/x] Newest /r/x/new"},
		{"/r/x/new", "For You /r/x Most Points /r/x/top [Newest /r/x/new]", "Most Points /r/x [Newest /r/x/new]"},
		{"/r/x/top/", "For You /r/x [Most Points /r/x/top] Newest /r/x/new", "[Most Points /r/x] Newest /r/x/new"},
		{"/r/x/top?t=week", "For You /r/x?t=week [Most Points /r/x/top?t=week] Newest /r/x/new?t=week", "[Most Points /r/x/top?t=week] Newest /r/x/new?t=week"},
		{"/r/x/top?t=all", "[Most Points /r/x/top?t=all] Newest /r/x/new?t=all", "[Most Points /r/x/top?t=all] Newest /r/x/new?t=all"},
	} {
		for a, want := range map[*apptest.Test]string{l: test.with, without: test.without} {
			response := httptest.NewRecorder()
			a.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, test.path, nil))
			var got []string
			for _, link := range sortLinks.FindAllStringSubmatch(strings.ReplaceAll(response.Body.String(), "&amp;", "&"), -1) {
				label := link[3] + " " + link[1]
				if link[2] != "" {
					label = "[" + label + "]"
				}
				got = append(got, label)
			}
			if got := strings.Join(got, " "); got != want {
				t.Errorf("%s with a model %v: got %s", test.path, a == l, got)
			}
		}
	}
}

var topLinks = regexp.MustCompile(`<a href="([^"]*)" (aria-current="true")?>(All|Homepage|Top [^<]*)</a>`)

func TestTopsAreEachSitesOwn(t *testing.T) {
	l := apptest.New(t)
	const hackerNews = "Top 10 /hn?top=10 Top 20 /hn?top=20 Top 50% /hn?top=half Homepage /hn?top=homepage All /hn"
	const reddit = "All /reddit Top 10 /reddit?top=10 Top 20 /reddit?top=20 Top 50% /reddit?top=half"
	for path, want := range map[string][2]string{
		"/hn":                  {hackerNews, "All"},
		"/hn?top=homepage":     {hackerNews, "Homepage"},
		"/hn?top=half":         {hackerNews, "Top 50%"},
		"/hn?top=other":        {hackerNews, "All"},
		"/reddit":              {reddit, "All"},
		"/reddit?top=homepage": {reddit, "All"},
		"/youtube?top=10":      {"", ""},
	} {
		var links []string
		current := ""
		for _, link := range topLinks.FindAllStringSubmatch(l.Page(path), -1) {
			links = append(links, link[3]+" "+link[1])
			if link[2] != "" {
				current += link[3]
			}
		}
		if got := strings.Join(links, " "); got != want[0] || current != want[1] {
			t.Errorf("%s: got %s with %q chosen", path, got, current)
		}
	}
}

func TestHomepageShowsOnlyWhatIsOnItNow(t *testing.T) {
	l := apptest.New(t)
	today := store.Midnight(time.Now())
	for n, at := range []time.Time{today, today, today.AddDate(0, 0, -1), today.AddDate(0, 0, -1)} {
		if err := l.Store.Save(t.Context(), store.Item{Source: "hn", ExternalID: fmt.Sprint(n + 1), Title: fmt.Sprint("Story ", n+1), URL: "https://example.com", At: at}); err != nil {
			t.Fatal(err)
		}
	}
	// The same ID elsewhere isn't on it, nor is one that isn't held.
	if err := l.Store.Save(t.Context(), store.Item{Source: "reddit", ExternalID: "1", Title: "A post", Section: "one", At: today}); err != nil {
		t.Fatal(err)
	}
	if err := l.Store.SetHomepage(t.Context(), []string{"1", "3", "99"}); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string][]string{
		"/hn":              {"Story 2", "Story 1", "Story 4", "Story 3"},
		"/hn?top=homepage": {"Story 1", "Story 3"},
		"/front?day=" + today.AddDate(0, 0, -1).Format(time.DateOnly) + "&top=homepage": {"Story 3"},
	} {
		var got []string
		for _, title := range apptest.CardTitle.FindAllStringSubmatch(l.Page(path), -1) {
			got = append(got, title[1])
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: got %q, want %q", path, got, want)
		}
	}
	if i, err := l.Store.ByID(t.Context(), "reddit", "1"); err != nil || i.Homepage {
		t.Errorf("got %+v, %v", i, err)
	}
}

func TestLayoutIsRemembered(t *testing.T) {
	l := apptest.New(t)
	posts := []store.Item{
		{Source: "reddit", ExternalID: "1", Title: "One", Section: "one", Picture: "https://reddit.example/img/one.jpg", At: time.Now(),
			Media: store.Media{Kind: "video", Width: 720, Height: 1280, MP4: "https://reddit.example/vid/one.mp4"}},
		{Source: "reddit", ExternalID: "2", Title: "Two", Section: "two", At: time.Now()},
	}
	if err := l.Store.Save(t.Context(), posts...); err != nil {
		t.Fatal(err)
	}
	handler := l.Handler()
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/reddit?day=2026-01-31&view=list", nil))
	if location := response.Header().Get("Location"); location != "/reddit?day=2026-01-31" {
		t.Errorf("went to %q", location)
	}
	request := httptest.NewRequest(http.MethodGet, "/r/one", nil)
	request.AddCookie(response.Result().Cookies()[0])
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if !strings.Contains(response.Body.String(), `<body class="list `) {
		t.Error("the list wasn't kept")
	}
	if page := response.Body.String(); strings.Count(page, "<article") != 1 || strings.Contains(page, "<img") || strings.Contains(page, "<video") {
		t.Error("the list has another subreddit's post or its media")
	}
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/reddit", nil))
	if !strings.Contains(response.Body.String(), `<video width="288" height="512"`) {
		t.Error("the cards have no video in its shape")
	}
}
