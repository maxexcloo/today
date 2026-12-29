package web_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/maxexcloo/today/internal/apptest"
)

func pageTitles(page string) (titles []string) {
	for _, found := range apptest.CardTitle.FindAllStringSubmatch(page, -1) {
		titles = append(titles, found[1])
	}
	return titles
}

func TestBooksPage(t *testing.T) {
	l, _ := apptest.WithBooks(t)
	page := l.Page("/books")
	if got := pageTitles(page); !slices.Equal(got, []string{"A Tale", "A Plan", "A Novelty"}) {
		t.Errorf("got %q", got)
	}
	for _, want := range []string{
		"<title>BookOrbit · Today</title>", `<body class="thumbnails`, "<h2>Reading</h2>", "<h2>Want to Read</h2>", "<h2>Recently Added</h2>",
		"<span>Reading · 42%</span>", "<span>Want to Read</span>", "<span>Finished</span>", `<div class="grid covers">`, `<main data-stories class="alone">`, `class="artwork" src="/bookorbit/cover/11?v=a&#43;b"`, `href="https://books.example/book/11"`,
		`href="/search?in=book&amp;q=Ann&#43;Author%2C&#43;Ben&#43;Writer"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("no %q", want)
		}
	}
	if strings.Contains(page[strings.Index(page, "<main"):], "<time") {
		t.Error("a book has a time")
	}
	if page := l.Page("/queue"); strings.Contains(page, `class="alone"`) {
		t.Error("Queue hides its sources' icons")
	}
	for _, view := range []string{"cards", "list"} {
		request := httptest.NewRequest(http.MethodGet, "/books", nil)
		request.AddCookie(&http.Cookie{Name: "view-book", Value: view})
		response := httptest.NewRecorder()
		l.Handler().ServeHTTP(response, request)
		if page := response.Body.String(); !strings.Contains(page, `<body class="`+view) || !strings.Contains(page, "Reading · 42%") || strings.Contains(page, `class="picture artwork cover"`) != (view == "cards") {
			t.Errorf("%s: got %s", view, page)
		}
	}
	l.Do(`UPDATE items SET read = 1 WHERE external_id = '11' AND source = 'book'`)
	if got := pageTitles(l.Page("/books?unread=1")); !slices.Equal(got, []string{"A Plan", "A Novelty"}) {
		t.Errorf("got %q", got)
	}
	for status, want := range map[string]string{"rereading": "Rereading · 15%", "on_hold": "On Hold · 15%", "unread": "15%", "": "15%", "finished": "Finished"} {
		l.Do(`UPDATE books SET status = ?, progress = 15 WHERE item_id = (SELECT id FROM items WHERE source = 'book' AND external_id = '11')`, status)
		if !strings.Contains(l.Page("/books"), "<span>"+want+"</span>") {
			t.Errorf("%s doesn't show as %s", status, want)
		}
	}
	l.Do(`DELETE FROM items WHERE source = 'book'`)
	if page := l.Page("/books"); !strings.Contains(page, "No Books Yet") {
		t.Errorf("got %s", page)
	}
}

func TestQueueHasBooks(t *testing.T) {
	l, _ := apptest.WithBooks(t)
	l.Watch("2", "later")
	for path, want := range map[string][]string{
		"/queue":                 {"A video", "A Plan", "A Tale"},
		"/queue/book":            {"A Tale", "A Plan"},
		"/queue/book?sort=new":   {"A Plan", "A Tale"},
		"/queue/book?sort=old":   {"A Tale", "A Plan"},
		"/queue/book?sort=title": {"A Plan", "A Tale"},
		"/queue/youtube":         {"A video"},
	} {
		if got := pageTitles(l.Page(path)); !slices.Equal(got, want) {
			t.Errorf("%s: got %q, want %q", path, got, want)
		}
	}
	var services []string
	for _, link := range sideLink.FindAllStringSubmatch(apptest.Sidebar.FindString(l.Page("/queue/book")), -1) {
		if strings.Count(link[1], "/") < 3 && !strings.HasPrefix(link[1], "/playlist") && !slices.Contains([]string{"/queue/in-progress", "/queue/playlist", "/queue/unplayed"}, link[1]) {
			services = append(services, link[3]+" "+link[4]+" "+link[2])
		}
	}
	if want := []string{"All 3 ", `BookOrbit 2 aria-current="page"`, "Pocket Casts 0 ", "Stremio 0 ", "YouTube 1 "}; !slices.Equal(services, want) {
		t.Errorf("got %q, want %q", services, want)
	}
	l.Do(`DELETE FROM items WHERE source = 'book'`)
	if page := l.Page("/queue/book"); !strings.Contains(page, "Books you are reading or want to read") {
		t.Errorf("got %s", page)
	}
}

func TestBooksNeedBookOrbit(t *testing.T) {
	l := apptest.WithLists(t)
	for _, path := range []string{"/books", "/queue/book", "/bookorbit/cover/1"} {
		if code := l.Code(path); code != http.StatusNotFound {
			t.Errorf("%s: got %d", path, code)
		}
	}
	for _, path := range []string{"/youtube", "/queue"} {
		if page := l.Page(path); strings.Contains(page, `href="/books"`) || strings.Contains(page, "BookOrbit") {
			t.Errorf("%s mentions books", path)
		}
	}
	for _, path := range []string{"/api/briefing", "/api/queue"} {
		if answer := l.Page(path); strings.Contains(answer, `"book"`) {
			t.Errorf("%s: got %s", path, answer)
		}
	}
	if got := use(t, l, "get_queue", `{"service":"book"}`, true); got != "service must be youtube, podcast or stremio" {
		t.Errorf("said %q", got)
	}
}

func TestAPIHasBooks(t *testing.T) {
	l, b := apptest.WithBooks(t)
	b.Asked = nil
	for path, want := range map[string][]string{
		"/api/queue?service=book":           {"A Tale", "A Plan"},
		"/api/queue":                        {"A Plan", "A Tale"},
		"/api/search?q=ann&in=book":         {"A Plan", "A Tale"},
		"/api/search?q=a+plan":              {"A Plan"},
		"/api/search?q=books.example":       {},
		"/api/search?q=ann+author&in=saved": {},
	} {
		expectTitles(t, path, ask(t, l, http.MethodGet, path, http.StatusOK).Items, want...)
	}
	expectTitles(t, "get_queue", found(t, l, "get_queue", `{"service":"book"}`).Items, "A Tale", "A Plan")
	if got := use(t, l, "get_queue", `{"service":"karakeep"}`, true); got != "service must be youtube, podcast, book or stremio" {
		t.Errorf("said %q", got)
	}
	if listed := send(t, l, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, http.StatusOK); !strings.Contains(string(listed.Result), `"enum":["youtube","podcast","book","stremio"]`) {
		t.Errorf("got %s", listed.Result)
	}
	l.Do(`UPDATE items SET at = unixepoch() WHERE source = 'book' AND external_id = '13'`)
	var counts struct {
		Unread struct {
			BySource map[string]int `json:"by_source"`
		}
		Queue map[string]int
	}
	overview := ask(t, l, http.MethodGet, "/api/briefing", http.StatusOK)
	if err := json.Unmarshal(overview.Counts, &counts); err != nil || counts.Unread.BySource["book"] != 1 || counts.Queue["book"] != 2 || counts.Queue["total"] != 2 {
		t.Errorf("got %s, %v", overview.Counts, err)
	}
	if !slices.Contains(apiTitles(overview.Top), "A Novelty") {
		t.Errorf("got %q", apiTitles(overview.Top))
	}
	if len(b.Asked) != 0 {
		t.Errorf("asked for %q", b.Asked)
	}
}

func TestBookOrbitKeyIsNeverShown(t *testing.T) {
	l, b := apptest.WithBooks(t)
	b.Down = true
	l.App.BookOrbit.Note(0, l.App.BookOrbit.Update(t.Context()))
	_, cards := serviceCards(l.Page("/settings"))
	if card := cards["BookOrbit"]; !strings.Contains(card, ">Not Updating<") || !strings.Contains(card, "answered 502 Bad Gateway") || !strings.Contains(card, "Sync Now") {
		t.Errorf("got %s", card)
	}
	for _, path := range []string{"/settings", "/books", "/queue", "/queue/book", "/search?q=a", "/api/briefing", "/api/queue", "/api/search?q=a"} {
		if strings.Contains(l.Page(path), apptest.BookKey) {
			t.Errorf("%s has the key", path)
		}
	}
	for _, name := range []string{"get_briefing", "get_queue"} {
		if strings.Contains(use(t, l, name, `{}`, false), apptest.BookKey) {
			t.Errorf("%s has the key", name)
		}
	}
}

func TestLibrariesHavePages(t *testing.T) {
	l, _ := apptest.WithBooks(t)
	sidebar := func(path string) (links []string) {
		for _, link := range sideLink.FindAllStringSubmatch(apptest.Sidebar.FindString(l.Page(path)), -1) {
			// The current one is there again, for when the rest are folded away.
			if shown := link[1] + " " + link[3] + " " + link[4] + " " + link[2]; strings.HasPrefix(link[1], "/books") && !slices.Contains(links, shown) {
				links = append(links, shown)
			}
		}
		return links
	}
	const current = `aria-current="page"`
	for _, test := range []struct {
		path, title     string
		titles, sidebar []string
	}{
		{"/books", "BookOrbit", []string{"A Tale", "A Plan", "A Novelty"}, []string{"/books BookOrbit 3 " + current, "/books/1 Fiction 2 ", "/books/2 Non-Fiction 1 "}},
		{"/books/1", "Fiction", []string{"A Tale", "A Novelty"}, []string{"/books BookOrbit 3 ", "/books/1 Fiction 2 " + current, "/books/2 Non-Fiction 1 "}},
		{"/books/2", "Non-Fiction", []string{"A Plan"}, []string{"/books BookOrbit 3 ", "/books/2 Non-Fiction 1 " + current, "/books/1 Fiction 2 "}},
	} {
		page := l.Page(test.path)
		if got := pageTitles(page); !slices.Equal(got, test.titles) {
			t.Errorf("%s: got %q, want %q", test.path, got, test.titles)
		}
		if !strings.Contains(page, "<title>"+test.title+" · Today</title>") {
			t.Errorf("%s isn't named %s", test.path, test.title)
		}
		if got := sidebar(test.path); !slices.Equal(got, test.sidebar) {
			t.Errorf("%s: got %q, want %q", test.path, got, test.sidebar)
		}
		l.Do(`DELETE FROM visits`) // Opening one moves it up.
	}
	if page := l.Page("/books/1"); !strings.Contains(page, "<h2>Reading</h2>") || strings.Contains(page, "<h2>Want to Read</h2>") || !strings.Contains(page, "<h2>Recently Added</h2>") {
		t.Error("the library has the wrong shelves")
	}

	l.Do(`UPDATE items SET read = 1 WHERE source = 'book' AND external_id = '11'`)
	if got := pageTitles(l.Page("/books/1?unread=1")); !slices.Equal(got, []string{"A Novelty"}) {
		t.Errorf("got %q", got)
	}
	l.Do(`DELETE FROM visits`)
	if got, want := sidebar("/books"), []string{"/books BookOrbit 2 " + current, "/books/1 Fiction 1 ", "/books/2 Non-Fiction 1 "}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}

	// One with books but no name isn't given their authors', and one with neither isn't there.
	l.Do(`DELETE FROM follows WHERE service = 'book'`)
	if page := l.Page("/books/1"); !strings.Contains(page, "<title>Untitled · Today</title>") {
		t.Error("a library without a name isn't Untitled")
	}
	if code := l.Code("/books/99"); code != http.StatusNotFound {
		t.Errorf("got %d", code)
	}
}
