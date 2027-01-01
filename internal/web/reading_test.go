package web_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/config"
	"github.com/maxexcloo/today/internal/store"
)

type readingItem struct {
	apiItem
	Place, Flair, Heading, Thread string
	Unlikely, Read, Saved         bool
}

type readingComment struct {
	Author, Body, At string
	Poster           bool
	Points           int
	Replies          []readingComment
}

// readingAnswer has what any of the addresses for a reader give.
type readingAnswer struct {
	Error   string
	Items   []readingItem
	Choices []struct {
		Name, Label string
		Options     []struct {
			Label, Value string
			Current      bool
		}
	}
	More       string
	Subreddits []struct {
		Name   string
		Unread int
	}
	Item                readingItem
	Link, Body, Summary string
	Replies             []readingComment
}

func read(t *testing.T, l *apptest.Test, path string, code int) (a readingAnswer) {
	t.Helper()
	response := httptest.NewRecorder()
	l.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
	if response.Code != code || response.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("%s: got %d with %v", path, response.Code, response.Header())
	}
	if err := json.Unmarshal(response.Body.Bytes(), &a); err != nil || (a.Error != "") != (code != http.StatusOK) {
		t.Errorf("%s: got %v from %s", path, err, response.Body)
	}
	return a
}

func (a readingAnswer) titles() []string {
	titles := []string{}
	for _, i := range a.Items {
		titles = append(titles, i.Title)
	}
	return titles
}

// shownTitles are those on a page, in order.
func shownTitles(l *apptest.Test, path string) []string {
	titles := []string{}
	for _, found := range apptest.CardTitle.FindAllStringSubmatch(l.Page(path), -1) {
		titles = append(titles, found[1])
	}
	return titles
}

// withStories has two days of stories and posts, and one from days before.
func withStories(t *testing.T) *apptest.Test {
	l := apptest.New(t)
	now := store.Midnight(time.Now()).Add(time.Hour)
	var items []store.Item
	for n, each := range []struct {
		source, section string
		points, ago     int
	}{
		{"hn", "example.com", 30, 0}, {"hn", "example.com", 90, 0}, {"hn", "example.com", 10, 1}, {"hn", "example.com", 70, 1}, {"hn", "example.com", 50, 4},
		{"reddit", "one", 40, 0}, {"reddit", "one", 80, 0}, {"reddit", "two", 5, 0}, {"reddit", "two", 60, 1}, {"reddit", "one", 20, 6},
	} {
		id := fmt.Sprint(n + 1)
		i := store.Item{Source: each.source, ExternalID: id, Title: "Story " + id, URL: "https://example.com/" + id, Section: each.section, Points: each.points, At: now.AddDate(0, 0, -each.ago).Add(time.Duration(n) * time.Second)}
		if i.DiscussionURL = store.HackerNewsThread + id; each.source == "reddit" {
			i.DiscussionURL = "https://reddit.example/r/" + each.section + "/comments/" + id + "/a_post/"
		}
		items = append(items, i)
	}
	if err := l.Store.Save(t.Context(), items...); err != nil {
		t.Fatal(err)
	}
	return l
}

func TestAPIStoriesAreAsOnTheirPages(t *testing.T) {
	l := withStories(t)
	l.Do(`UPDATE items SET read = 1 WHERE id IN (2, 7)`)
	l.Do(`INSERT INTO scores VALUES (1, 90), (4, 10), (6, 10), (9, 95)`)
	same := func(api, page string) {
		t.Helper()
		got := read(t, l, api, http.StatusOK)
		if want := shownTitles(l, page); !slices.Equal(got.titles(), want) || len(want) == 0 {
			t.Errorf("%s: got %q, want %q", api, got.titles(), want)
		}
	}
	everything := func() {
		t.Helper()
		for _, query := range []string{"", "&sort=top", "&sort=new", "&top=10", "&top=half", "&unread=1", "&day=" + time.Now().AddDate(0, 0, -4).Format(time.DateOnly)} {
			same("/api/stories?source=hn"+query, "/hn?"+query)
		}
		for _, query := range []string{"", "&sort=top", "&sort=balanced", "&sort=new", "&top=half", "&unread=1"} {
			same("/api/stories?source=reddit"+query, "/reddit?"+query)
		}
		same("/api/stories?source=reddit&sub=one", "/r/one")
		same("/api/stories?source=reddit&sub=one&sort=new", "/r/one/new")
	}
	everything()
	l.SetModel("http://127.0.0.1:1")
	everything()

	got := read(t, l, "/api/stories?source=hn&sort=top", http.StatusOK)
	if i := got.Items[0]; i.Title != "Story 2" || !i.Read || i.Saved || i.Thread != "/api/item?id=2" || i.Place != "example.com" || i.Heading != "Today" || i.Points != 90 {
		t.Errorf("got %+v", i)
	}
	if last := got.Items[len(got.Items)-1]; !last.Unlikely || last.Heading != "Yesterday" {
		t.Errorf("got %+v", last)
	}
	if c := got.Choices; len(c) != 2 || c[0].Name != "sort" || c[0].Options[0].Label != "For You" || c[0].Options[0].Current || c[0].Options[2].Value != "top" || !c[0].Options[2].Current || c[1].Name != "top" {
		t.Errorf("got %+v", c)
	}
	if i := read(t, l, "/api/stories?source=reddit&sub=two", http.StatusOK).Items[0]; i.Place != "r/two" || i.Thread != "/api/r/two/comments/"+i.Title[len("Story "):]+"/a_post/" {
		t.Errorf("got %+v", i)
	}
}

func TestAPIStoriesGoOn(t *testing.T) {
	l := withStories(t)
	// The next day with any, past those without.
	got := read(t, l, "/api/stories?source=hn&sort=top", http.StatusOK)
	if got = read(t, l, got.More, http.StatusOK); !slices.Equal(got.titles(), []string{"Story 5"}) || got.More != "" {
		t.Errorf("got %q and %q", got.titles(), got.More)
	}
	if got := read(t, l, "/api/stories?source=reddit&sub=two", http.StatusOK); got.More != "" {
		t.Errorf("more of r/two is at %q", got.More)
	}
	l.Do(`UPDATE items SET read = 1 WHERE id = 5`)
	if got := read(t, l, "/api/stories?source=hn&unread=1", http.StatusOK); got.More != "" {
		t.Errorf("more unread is at %q", got.More)
	}

	// Reading a page doesn't make the next one skip any.
	var items []store.Item
	for n := range 150 {
		items = append(items, store.Item{Source: "hn", ExternalID: fmt.Sprint(1000 + n), Title: fmt.Sprint("Many ", n), URL: fmt.Sprint("https://example.com/many/", n), Points: 1000 - n, At: store.Midnight(time.Now())})
	}
	if err := l.Store.Save(t.Context(), items...); err != nil {
		t.Fatal(err)
	}
	got = read(t, l, "/api/stories?source=hn&sort=top&unread=1", http.StatusOK)
	if len(got.Items) != 100 || got.Items[99].Title != "Many 99" {
		t.Fatalf("got %d up to %+v", len(got.Items), got.Items[len(got.Items)-1])
	}
	for _, i := range got.Items {
		if err := l.Store.Skip(t.Context(), *i.ID); err != nil {
			t.Fatal(err)
		}
	}
	got = read(t, l, got.More, http.StatusOK)
	if len(got.Items) != 54 || got.Items[0].Title != "Many 100" || got.More != "" {
		t.Errorf("got %d from %q, then %q", len(got.Items), got.Items[0].Title, got.More)
	}
}

func TestAPIStoriesInAPeriodTopAndSaved(t *testing.T) {
	l := withStories(t)
	l.Do(`INSERT INTO listed (period, item_id) VALUES ('week', 10), ('week', 9)`)
	got := read(t, l, "/api/stories?source=reddit&t=week", http.StatusOK)
	if !slices.Equal(got.titles(), []string{"Story 9", "Story 10"}) || got.Items[0].Heading != "This Week" || got.More != "" {
		t.Errorf("got %+v", got)
	}
	l.Do(`UPDATE items SET read = 1 WHERE id = 2`)
	if got := read(t, l, "/api/stories?source=top", http.StatusOK); !slices.Equal(got.titles()[:3], []string{"Story 7", "Story 4", "Story 9"}) || len(got.Choices) != 0 {
		t.Errorf("got %+v", got)
	}

	l = apptest.WithPages(t)
	l.Karakeep.Bookmarks = map[string]string{"loose": "https://example.com/loose", "thread": "https://news.ycombinator.com/item?id=70"}
	l.SyncAll(false)
	l.Mark("1")
	l.Do(`UPDATE items SET read = 1 WHERE id = 1`)
	before := contents(t, l)
	got = read(t, l, "/api/stories?source=saved", http.StatusOK)
	titles := got.titles()
	slices.Sort(titles)
	if !slices.Equal(titles, []string{"A story", "loose", "thread"}) {
		t.Errorf("got %q", titles)
	}
	for _, i := range got.Items {
		thread := map[string]string{"A story": "/api/item?id=1", "thread": "/api/item?id=70"}[i.Title]
		if !i.Saved || i.Read != (i.Title == "A story") || i.Thread != thread || (i.ID != nil) != (i.Title == "A story") {
			t.Errorf("got %+v", i)
		}
	}
	if got := read(t, l, "/api/stories?source=saved&unread=1", http.StatusOK); len(got.Items) != 2 {
		t.Errorf("got %q unread", got.titles())
	}
	// A bookmark's thread opens without becoming an item here.
	l.Web["https://hn.algolia.com/api/v1/items/70"] = `{"author":"poster","url":"https://example.com/old","children":[]}`
	if got := read(t, l, "/api/item?id=70", http.StatusOK); got.Item.ID != nil || got.Item.Title != "thread" || !got.Item.Saved || got.Link != "https://example.com/old" {
		t.Errorf("got %+v", got)
	}
	if after := contents(t, l); after != before {
		t.Errorf("the database went from %s to %s", before, after)
	}
	// Pressing a button on one without an ID goes by its address.
	if code := l.Post("/item/0/read", url.Values{"source": {"hn"}, "url": {"https://news.ycombinator.com/item?id=70"}}); code != http.StatusSeeOther {
		t.Errorf("got %d", code)
	}
	if got := read(t, l, "/api/item?id=70", http.StatusOK); got.Item.ID == nil || !got.Item.Read {
		t.Errorf("got %+v", got.Item)
	}
}

func TestAPISubreddits(t *testing.T) {
	l := withStories(t)
	l.Store.SetSetting(t.Context(), "subreddits", "two one three")
	l.Do(`UPDATE items SET read = 1 WHERE id = 7`)
	var got []string
	for _, each := range read(t, l, "/api/subreddits", http.StatusOK).Subreddits {
		got = append(got, fmt.Sprint(each.Name, " ", each.Unread))
	}
	slices.Sort(got)
	if !slices.Equal(got, []string{"one 1", "three 0", "two 2"}) {
		t.Errorf("got %q", got)
	}
}

func TestAPIThread(t *testing.T) {
	l := withStories(t)
	l.SetModel("http://127.0.0.1:1")
	replies := strings.Repeat(`,{"author":"more","created_at":"2026-01-02T03:04:05.000Z","text":"More","children":[]}`, 9)
	l.Web = map[string]string{"https://hn.algolia.com/api/v1/items/1": `{"author":"poster","text":"Why?<script>alert(1)</script>","children":[
		{"author":"reader","created_at":"2026-01-02T03:04:05.000Z","text":"Because <i>so</i><img src=x onerror=alert(1)>","children":[{"author":"poster","created_at":"2026-01-02T03:05:05.000Z","text":"Thanks","children":[]}]}` + replies + `]}`}
	before := contents(t, l)
	got := read(t, l, "/api/item?id=1", http.StatusOK)
	if got.Item.Title != "Story 1" || got.Item.Read || got.Item.Comments != 11 || got.Body != "<p>Why?</p>" && got.Body != "<p>Why?" || got.Summary != "" || len(got.Replies) != 10 {
		t.Errorf("got %+v", got)
	}
	first := got.Replies[0]
	if first.Author != "reader" || first.Poster || first.At != "2026-01-02T03:04:05Z" || !strings.Contains(first.Body, "<i>so</i>") || strings.Contains(first.Body, "onerror") || len(first.Replies) != 1 || !first.Replies[0].Poster || first.Replies[0].Replies == nil {
		t.Errorf("got %+v", first)
	}
	if err := l.Store.SetSummary(t.Context(), 1, 11, "They agree."); err != nil {
		t.Fatal(err)
	}
	if got := read(t, l, "/api/item?id=1", http.StatusOK); got.Summary != "They agree." {
		t.Errorf("got %q", got.Summary)
	}
	l.Do(`DELETE FROM summaries`)
	if after := contents(t, l); after != before {
		t.Errorf("the database went from %s to %s", before, after)
	}

	read(t, l, "/api/item?id=2", http.StatusBadGateway)
	read(t, l, "/api/item?id=999", http.StatusNotFound)
	read(t, l, "/api/item?id=x", http.StatusNotFound)
	read(t, l, "/api/item", http.StatusNotFound)
	read(t, l, "/api/r/one/comments/999/a_post/", http.StatusNotFound)
}

func TestAPIThreadHidesWhyItFailed(t *testing.T) {
	l := withStories(t)
	redlib := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/r/one/comments/6/a_post/" {
			t.Errorf("asked for %s", r.URL)
		}
		http.Error(w, "hidden-body", http.StatusForbidden)
	}))
	defer redlib.Close()
	l.Config.Redlib = config.Redlib{PublicURL: "https://reddit.example", URL: redlib.URL}
	l.Build()
	if got := read(t, l, "/api/r/one/comments/6/a_post/", http.StatusBadGateway); got.Error != "The comments didn't load. Try again shortly." {
		t.Errorf("said %q", got.Error)
	}
}

func TestAPIReadingRefuses(t *testing.T) {
	l := withStories(t)
	for _, path := range []string{"/api/stories", "/api/stories?source=youtube", "/api/stories?source=hn&day=today", "/api/stories?source=hn&from=-1", "/api/stories?source=hn&from=x"} {
		read(t, l, path, http.StatusBadRequest)
	}
	read(t, l, "/api/stories?source=saved", http.StatusNotFound) // Without Karakeep.
	for _, path := range []string{"/api/item?id=1", "/api/stories?source=hn", "/api/subreddits"} {
		ask(t, l, http.MethodPost, path, http.StatusMethodNotAllowed)
	}
}

// The KOReader plugin isn't a browser, so it sends neither Origin nor Sec-Fetch-Site. It asks for an answer without a
// page as the script does.
func TestPressesFromAPlugin(t *testing.T) {
	l := apptest.WithPages(t)
	press := func(path, body, origin string, want int) {
		t.Helper()
		request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		request.Header.Set("Sec-Fetch-Dest", "empty")
		if origin != "" {
			request.Header.Set("Origin", origin)
		}
		response := httptest.NewRecorder()
		if l.Handler().ServeHTTP(response, request); response.Code != want || response.Body.Len() != 0 && want == http.StatusNoContent {
			t.Errorf("%s: got %d and %s", path, response.Code, response.Body)
		}
	}
	expect := func(isRead, saved bool) {
		t.Helper()
		if i := read(t, l, "/api/stories?source=hn", http.StatusOK).Items[0]; i.Read != isRead || i.Saved != saved {
			t.Errorf("got %+v", i)
		}
	}
	press("/item/1/skip", "", "", http.StatusNoContent)
	expect(true, false)
	press("/item/1/unread", "", "", http.StatusNoContent)
	expect(false, false)
	// Unlike Undo, it also works on one that was opened.
	press("/item/1/read", "", "", http.StatusNoContent)
	press("/item/1/unskip", "", "", http.StatusNoContent)
	expect(true, false)
	press("/item/1/unread", "", "", http.StatusNoContent)
	expect(false, false)
	press("/item/1/save", "value=1", "", http.StatusNoContent)
	press("/item/1/save", "value=1", "", http.StatusNoContent)
	expect(false, true)
	press("/item/1/save", "value=0", "", http.StatusNoContent)
	expect(false, false)
	press("/item/999/read", "", "", http.StatusNotFound)
	press("/item/1/read", "", "https://elsewhere.example", http.StatusForbidden)
	expect(false, false)
}
