package web_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/config"
	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
)

type apiItem struct {
	ID                                *int64
	Title, URL, Source, Section, Text string
	DiscussionURL                     string `json:"discussion_url"`
	Points, Comments, Duration        int
	At                                string
}

type apiCounts struct{ Total, YouTube, Podcast int }

// apiAnswer has what any of the addresses give.
type apiAnswer struct {
	Error, Query string
	GeneratedAt  string `json:"generated_at"`
	Briefing     *struct {
		At     string
		Points []apiItem
	}
	Top, Items []apiItem
	Lists      []struct {
		ID    int64
		Title string
		Count int
	}
	Status []struct {
		ID, Name  string
		Updated   *string
		Failed    bool
		LastError string `json:"last_error"`
	}
	Counts json.RawMessage
}

// ask reads an address of the API, checking what every answer has.
func ask(t *testing.T, l *apptest.Test, method, path string, code int) (a apiAnswer) {
	t.Helper()
	response := httptest.NewRecorder()
	l.Handler().ServeHTTP(response, httptest.NewRequest(method, path, nil))
	header := response.Header()
	if response.Code != code || header.Get("Content-Type") != "application/json; charset=utf-8" || header.Get("Cache-Control") != "no-store" {
		t.Errorf("%s %s: got %d with %v", method, path, response.Code, header)
	}
	if err := json.Unmarshal(response.Body.Bytes(), &a); err != nil || (a.Error != "") != (code != http.StatusOK) {
		t.Errorf("%s %s: got %v from %s", method, path, err, response.Body)
	}
	return a
}

func apiTitles(items []apiItem) []string {
	titles := []string{}
	for _, i := range items {
		titles = append(titles, i.Title)
	}
	return titles
}

// expectTitles checks what an address gives, in order.
func expectTitles(t *testing.T, path string, items []apiItem, want ...string) {
	t.Helper()
	if got := apiTitles(items); !slices.Equal(got, want) {
		t.Errorf("%s: got %q, want %q", path, got, want)
	}
}

// expectCounts checks the counts of a Queue.
func expectCounts(t *testing.T, raw json.RawMessage, want apiCounts) {
	t.Helper()
	var got apiCounts
	if err := json.Unmarshal(raw, &got); err != nil || got != want {
		t.Errorf("got %s, %v, want %+v", raw, err, want)
	}
}

// change saves the preferences with a change.
func change(t *testing.T, l *apptest.Test, with func(*store.Preferences)) {
	t.Helper()
	p, err := l.Store.Preferences(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	with(&p)
	if err := l.Store.SavePreferences(t.Context(), p); err != nil {
		t.Fatal(err)
	}
}

// brief keeps a briefing about item 1.
func brief(t *testing.T, l *apptest.Test, at time.Time) {
	t.Helper()
	made, _ := json.Marshal(integration.Briefing{At: at, Points: []integration.Point{{ID: 1, Text: "A tale."}}})
	if err := l.Store.SetSetting(t.Context(), "briefing", string(made)); err != nil {
		t.Fatal(err)
	}
}

func TestAPIBriefing(t *testing.T) {
	l := apptest.New(t)
	now := time.Now()
	const thread = "https://news.ycombinator.com/item?id=1"
	if err := l.Store.Save(t.Context(),
		store.Item{Source: "hn", ExternalID: "1", Title: "Few points", URL: "https://example.com/1", DiscussionURL: thread, Points: 5, Comments: 3, At: now},
		store.Item{Source: "reddit", ExternalID: "2", Title: "Many points", URL: "https://example.com/2", Section: "example", Points: 50, At: now},
		store.Item{Source: "hn", ExternalID: "3", Title: "Newer", URL: "https://example.com/3", Points: 7, At: now},
		store.Item{Source: "hn", ExternalID: "4", Title: "Older", URL: "https://example.com/4", Points: 7, At: now.Add(-time.Second)},
		store.Item{Source: "hn", ExternalID: "5", Title: "Read", URL: "https://example.com/5", Points: 90, At: now},
		store.Item{Source: "hn", ExternalID: "6", Title: "Days old", URL: "https://example.com/6", Points: 90, At: now.AddDate(0, 0, -3)},
		store.Item{Source: "link", ExternalID: "7", Title: "Added here", URL: "https://example.com/7", Points: 90, At: now},
	); err != nil {
		t.Fatal(err)
	}
	l.Do(`UPDATE items SET read = 1 WHERE external_id = '5'`)
	l.Do(`INSERT INTO scores VALUES (1, 90), (2, 10)`)
	brief(t, l, now.Add(-time.Hour))

	// Without a model there is no briefing, and scores from before don't count.
	const path = "/api/briefing"
	got := ask(t, l, http.MethodGet, path, http.StatusOK)
	expectTitles(t, path, got.Top, "Many points", "Newer", "Older", "Few points")
	if at, err := time.Parse(time.RFC3339, got.GeneratedAt); err != nil || !strings.HasSuffix(got.GeneratedAt, "Z") || time.Since(at) > time.Minute || got.Briefing != nil {
		t.Errorf("got %+v", got)
	}
	var counts struct {
		Unread struct {
			Total    int
			BySource map[string]int `json:"by_source"`
		}
		Saved int
		Queue apiCounts
	}
	if err := json.Unmarshal(got.Counts, &counts); err != nil {
		t.Fatal(err)
	}
	if want := map[string]int{"hn": 3, "podcast": 0, "reddit": 1, "youtube": 0}; counts.Unread.Total != 4 || !maps.Equal(counts.Unread.BySource, want) || counts.Saved != 0 || counts.Queue != (apiCounts{}) {
		t.Errorf("got %s", got.Counts)
	}
	expectTitles(t, path, ask(t, l, http.MethodGet, path+"?limit=1", http.StatusOK).Top, "Many points")

	l.SetModel("http://127.0.0.1:1")
	got = ask(t, l, http.MethodGet, path, http.StatusOK)
	expectTitles(t, path, got.Top, "Few points", "Newer", "Older", "Many points")
	if i := got.Top[0]; *i.ID != 1 || i.URL != "https://example.com/1" || i.DiscussionURL != thread || i.Source != "hn" || i.Points != 5 || i.Comments != 3 || i.At != now.UTC().Format(time.RFC3339) {
		t.Errorf("got %+v", i)
	}
	if b := got.Briefing; b == nil || b.At != now.Add(-time.Hour).UTC().Format(time.RFC3339) || len(b.Points) != 1 || *b.Points[0].ID != 1 || b.Points[0].Text != "A tale." || b.Points[0].Title != "Few points" || b.Points[0].DiscussionURL != thread {
		t.Errorf("got %+v", b)
	}

	change(t, l, func(p *store.Preferences) { p.Ranking = false })
	got = ask(t, l, http.MethodGet, path, http.StatusOK)
	if expectTitles(t, path, got.Top, "Many points", "Newer", "Older", "Few points"); got.Briefing == nil {
		t.Error("the briefing went with ranking")
	}
	change(t, l, func(p *store.Preferences) { p.Briefing = false })
	if ask(t, l, http.MethodGet, path, http.StatusOK).Briefing != nil {
		t.Error("a briefing is given while it is off")
	}
	change(t, l, func(p *store.Preferences) { p.Briefing = true })
	brief(t, l, now.Add(-25*time.Hour))
	if ask(t, l, http.MethodGet, path, http.StatusOK).Briefing != nil {
		t.Error("an old briefing is given")
	}
}

func TestAPIStatus(t *testing.T) {
	l := apptest.WithLists(t)
	l.App.Karakeep.Note(time.Hour, &integration.StatusError{Code: http.StatusForbidden, Message: "hidden-message", Body: []byte("hidden-body")})
	l.App.YouTube.Note(time.Hour, nil)
	names := []string{}
	for _, s := range ask(t, l, http.MethodGet, "/api/briefing", http.StatusOK).Status {
		names = append(names, s.Name)
		if want := s.ID == "karakeep"; s.Failed != want || (s.LastError == "answered 403 Forbidden") != want || (s.Updated != nil) != (s.ID == "youtube") {
			t.Errorf("got %+v", s)
		}
	}
	if want := []string{"Hacker News", "Karakeep", "Reddit", "YouTube"}; !slices.Equal(names, want) {
		t.Errorf("got %q", names)
	}
	// A sign-in that YouTube ended is a failure to show, and one the reader ended isn't.
	l.App.YouTube.Note(time.Hour, errors.New("connect it again"))
	l.Store.SetSetting(t.Context(), "youtube-token", "")
	if got := ask(t, l, http.MethodGet, "/api/briefing", http.StatusOK).Status; len(got) != 4 || !got[3].Failed {
		t.Errorf("got %+v", got)
	}
	l.App.YouTube.Rest()
	if got := ask(t, l, http.MethodGet, "/api/briefing", http.StatusOK).Status; len(got) != 3 {
		t.Errorf("got %+v", got)
	}
}

func TestAPIQueue(t *testing.T) {
	l := apptest.WithPodcasts(t)
	l.YouTube.Others = []string{"Music"}
	l.YouTube.Entries = map[string]string{"a": "song", "b": "talk"}
	l.YouTube.Holders = map[string]string{"a": "Music", "b": "mine"}
	l.Sync(false)
	l.Casts.UpNext = []string{apptest.UUID(1)}
	l.Again(false)
	expect := func(path string, want apiCounts, titles ...string) {
		t.Helper()
		got := ask(t, l.Test, http.MethodGet, path, http.StatusOK)
		found := apiTitles(got.Items)
		slices.Sort(found)
		if !slices.Equal(found, titles) {
			t.Errorf("%s: got %q, want %q", path, found, titles)
		}
		expectCounts(t, got.Counts, want)
	}
	both := apiCounts{Total: 3, YouTube: 1, Podcast: 2} // The second episode is only unplayed.
	expect("/api/queue", both, "Episode 1", "Episode 2", "talk")
	expect("/api/queue?service=youtube", both, "talk")
	expect("/api/queue?service=podcast", both, "Episode 1", "Episode 2")
	for _, i := range ask(t, l.Test, http.MethodGet, "/api/queue", http.StatusOK).Items {
		// The video is only a playlist's entry, not an item.
		if episode := i.Source == "podcast"; (i.ID != nil) != episode || (i.Duration == 60*62) != episode {
			t.Errorf("got %+v", i)
		}
	}
	if got := ask(t, l.Test, http.MethodGet, "/api/queue?limit=1", http.StatusOK); len(got.Items) != 1 {
		t.Errorf("got %+v", got.Items)
	} else {
		expectCounts(t, got.Counts, both)
	}
	var counts struct{ Queue json.RawMessage }
	json.Unmarshal(ask(t, l.Test, http.MethodGet, "/api/briefing", http.StatusOK).Counts, &counts)
	expectCounts(t, counts.Queue, both)

	change(t, l.Test, func(p *store.Preferences) { p.KeptApart = []string{} })
	expect("/api/queue", apiCounts{Total: 4, YouTube: 2, Podcast: 2}, "Episode 1", "Episode 2", "song", "talk")
}

func TestAPISavedAndSearch(t *testing.T) {
	l := apptest.WithPages(t)
	l.Karakeep.Bookmarks = map[string]string{"away": "https://example.com/away", "loose": "https://example.com/loose"}
	l.Karakeep.Lists["nested"] = []string{"away"}
	l.SyncAll(false)
	l.Mark("1")
	l.Asked = nil

	got := ask(t, l, http.MethodGet, "/api/saved", http.StatusOK)
	titles := apiTitles(got.Items)
	slices.Sort(titles)
	if !slices.Equal(titles, []string{"A story", "away", "loose"}) {
		t.Errorf("got %q", titles)
	}
	var lists []string
	for _, each := range got.Lists {
		lists = append(lists, fmt.Sprint(each.Title, " ", each.Count))
	}
	if !slices.Equal(lists, []string{"mine 1", "shared 0", "smart 0"}) || got.Lists[0].ID != l.ListOf("karakeep", "mine").ID {
		t.Errorf("got %q", lists)
	}
	var counts struct{ Saved int }
	if json.Unmarshal(ask(t, l, http.MethodGet, "/api/briefing", http.StatusOK).Counts, &counts); counts.Saved != 3 {
		t.Errorf("counted %d saved", counts.Saved)
	}
	if n := len(ask(t, l, http.MethodGet, "/api/saved?limit=2", http.StatusOK).Items); n != 2 {
		t.Errorf("got %d of 2", n)
	}
	if n := len(ask(t, l, http.MethodGet, "/api/search?q=example.com", http.StatusOK).Items); n < 2 {
		t.Errorf("got %d matching example.com, want at least 2", n)
	}
	if n := len(ask(t, l, http.MethodGet, "/api/search?q=example.com&limit=1", http.StatusOK).Items); n != 1 {
		t.Errorf("got %d of 1", n)
	}
	mine := apptest.Itoa(l.ListOf("karakeep", "mine").ID)
	for path, want := range map[string][]string{
		"/api/saved?list=" + mine: {"away"},
		"/api/saved?list=" + apptest.Itoa(l.ListOf("karakeep", "shared").ID): {},
		"/api/search?q=story":                  {"A story"},
		"/api/search?q=STORY&in=hn":            {"A story"},
		"/api/search?q=story&in=reddit":        {},
		"/api/search?q=story&in=saved":         {"A story"},
		"/api/search?q=away&in=" + mine:        {"away"},
		"/api/search?q=nothing-is-called-this": {},
	} {
		got := ask(t, l, http.MethodGet, path, http.StatusOK)
		if expectTitles(t, path, got.Items, want...); got.Items == nil {
			t.Errorf("%s: its items are null", path)
		}
	}
	if len(l.Asked) != 0 {
		t.Errorf("asked for %q", l.Asked)
	}
}

func TestAPIRefuses(t *testing.T) {
	l, bare := apptest.WithPages(t), apptest.New(t)
	l.Asked = nil
	for _, path := range []string{
		"/api/briefing?limit=51", "/api/briefing?limit=0", "/api/queue?limit=101", "/api/queue?limit=-1", "/api/queue?service=karakeep",
		"/api/saved?limit=", "/api/saved?limit=ten", "/api/search", "/api/search?q=", "/api/search?q=+", "/api/search?q=a&limit=101",
	} {
		ask(t, l, http.MethodGet, path, http.StatusBadRequest)
	}
	for _, path := range []string{
		"/api/", "/api/other", "/api/saved?list=999", "/api/saved?list=mine", "/api/saved?list=" + apptest.Itoa(l.ListOf("youtube", "mine").ID),
		"/api/search?q=a&in=other", "/api/search?q=a&in=hn-all",
	} {
		ask(t, l, http.MethodGet, path, http.StatusNotFound)
	}
	ask(t, bare, http.MethodGet, "/api/saved", http.StatusNotFound)
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		ask(t, l, method, "/api/briefing", http.StatusMethodNotAllowed)
	}
	if len(l.Asked) != 0 {
		t.Errorf("asked for %q", l.Asked)
	}
	l.Store.Close()
	if got := ask(t, l, http.MethodGet, "/api/briefing", http.StatusInternalServerError).Error; strings.Contains(got, "sql") {
		t.Errorf("said %q", got)
	}
}

// contents is everything the database holds.
func contents(t *testing.T, l *apptest.Test) string {
	t.Helper()
	var all strings.Builder
	for _, table := range append(slices.Sorted(maps.Keys(l.Stored())), "settings") {
		// The empty value is a second column to sort by for a table with only one.
		rows, err := l.DB.QueryContext(t.Context(), `SELECT *, '' FROM `+table+` ORDER BY 1, 2`)
		if err != nil {
			t.Fatal(err)
		}
		columns, _ := rows.Columns()
		for rows.Next() {
			values := make([]any, len(columns))
			for n := range values {
				values[n] = new(any)
			}
			if err := rows.Scan(values...); err != nil {
				t.Fatal(err)
			}
			for _, v := range values {
				fmt.Fprintf(&all, "%v|", *v.(*any))
			}
			fmt.Fprintln(&all, table)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		rows.Close()
	}
	return all.String()
}

// withSecrets is the app with every key and token set and failures that quote them, all starting with hidden-.
// It also counts what is asked of the services from then on.
func withSecrets(t *testing.T) (l *apptest.Test, asked *int) {
	t.Helper()
	l, asked = apptest.WithPages(t), new(int)
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		*asked++
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(service.Close)
	l.YouTubeAPI = service.URL
	l.Config.BookOrbit = config.BookOrbit{URL: service.URL, PublicURL: service.URL, Key: "hidden-bookorbit"}
	l.Config.Google = config.Google{ID: "hidden-id", Secret: "hidden-secret"}
	l.Config.HomeAssistant = config.Service{URL: service.URL, Key: "hidden-home"}
	l.Config.Karakeep = config.Service{URL: service.URL, Key: "hidden-karakeep"}
	l.Config.Miniflux = config.Service{URL: service.URL, Key: "hidden-miniflux"}
	l.Config.OpenAI = config.OpenAI{URL: service.URL, Key: "hidden-ai", Model: "hidden-model"}
	l.Config.Trakt = config.Trakt{ID: "hidden-client", Secret: "hidden-trakt"}
	l.TraktAPI = service.URL
	l.Build()
	l.App.PocketCasts.API = service.URL
	for name, value := range map[string]string{"youtube-token": `{"access_token":"hidden-access","refresh_token":"hidden-refresh"}`, apptest.PodcastToken: "hidden-podcast", apptest.TraktToken: `{"access_token":"hidden-access","refresh_token":"hidden-refresh"}`, "subreddits": "example"} {
		if err := l.Store.SetSetting(t.Context(), name, value); err != nil {
			t.Fatal(err)
		}
	}
	brief(t, l, time.Now())
	refused := &integration.StatusError{Code: http.StatusForbidden, Message: "hidden-message", Body: []byte("hidden-body")}
	l.App.BookOrbit.Note(time.Hour, refused)
	l.App.HomeAssistant.Note(time.Hour, refused)
	l.App.Karakeep.Note(time.Hour, refused)
	l.App.YouTube.Note(time.Hour, refused)
	l.App.PocketCasts.Note(time.Hour, refused)
	l.App.Trakt.Note(time.Hour, refused)
	l.Asked = nil
	return l, asked
}

func TestAPIChangesNothingAndHidesSecrets(t *testing.T) {
	l, asked := withSecrets(t)
	before := contents(t, l)
	for _, path := range []string{"/api/briefing", "/api/queue", "/api/saved", "/api/saved?list=" + apptest.Itoa(l.ListOf("karakeep", "mine").ID), "/api/search?q=a", "/api/search?q=hidden", "/api/search?q=a&in=hn-all"} {
		if body := l.Page(path); !json.Valid([]byte(body)) || strings.Contains(body, "hidden-") {
			t.Errorf("%s: got %s", path, body)
		}
	}
	if after := contents(t, l); after != before {
		t.Errorf("the database went from %s to %s", before, after)
	}
	if got := l.Count(`SELECT count(*) FROM visits`); got != 0 || *asked != 0 || len(l.Asked) != 0 {
		t.Errorf("counted %d visits, and asked %d times and for %q", got, *asked, l.Asked)
	}
}
