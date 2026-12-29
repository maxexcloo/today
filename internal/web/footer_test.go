package web_test

import (
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/config"
	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
)

var footerStatus = regexp.MustCompile(`<span>([A-Z][A-Za-z ]*?) (?:1 Minute Ago|Just Now|<b|\d)`)

// footer has the names of the syncs at the end of a page.
func footer(t *testing.T, page string) string {
	t.Helper()
	_, rest, found := strings.Cut(page, "<footer>")
	if !found {
		t.Fatalf("no footer in %s", page)
	}
	shown, _, _ := strings.Cut(rest, "</footer>")
	var names []string
	for _, status := range footerStatus.FindAllStringSubmatch(shown, -1) {
		names = append(names, status[1])
	}
	if len(names) != strings.Count(shown, "<span>") {
		t.Errorf("got %s", shown)
	}
	return strings.Join(names, ", ")
}

func TestFooterHasOnlyThePagesSyncs(t *testing.T) {
	l, _ := apptest.WithHome(t)
	l.Config.BookOrbit = config.BookOrbit{Key: "key", PublicURL: "https://books.example", URL: "http://127.0.0.1:1"}
	l.Config.Google = config.Google{ID: "id", Secret: "secret"}
	l.Config.Karakeep = config.Service{Key: "key", URL: "http://127.0.0.1:1"}
	l.SetMiniflux("http://127.0.0.1:1")
	l.SetModel("http://127.0.0.1:1")
	if err := l.Store.Save(t.Context(), store.Item{Source: "hn", ExternalID: "1", Title: "A story", URL: "https://example.com/1", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	l.Do(`INSERT INTO lists (id, service, remote_id, title) VALUES (91, 'karakeep', 'k', 'Links'), (92, 'podcast', 'p', 'Shows'), (93, 'youtube', 'y', 'Videos')`)
	l.Do(`INSERT INTO follows (service, id, title) VALUES ('book', '1', 'Fiction'), ('podcast', ?, 'A Show'), ('youtube', 'one', 'A Channel')`, apptest.UUID(1))
	for name, value := range map[string]string{"pocketcasts-token": "token", "youtube-token": `{"access_token":"token"}`} {
		if err := l.Store.SetSetting(t.Context(), name, value); err != nil {
			t.Fatal(err)
		}
	}
	for _, each := range l.App.Registry.All() {
		if tracked, ok := each.(interface{ Note(time.Duration, error) }); ok {
			tracked.Note(time.Hour, nil)
		}
	}
	l.App.AI.Start(t.Context()) // Neither has anything to ask yet.
	for range 200 {
		if len(l.App.AI.Reports()) == 2 && !slices.ContainsFunc(l.App.AI.Reports(), func(s integration.Status) bool { return s.Next.IsZero() }) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := len(l.App.Registry.Reports()); got != 11 {
		t.Fatalf("%d are reported", got)
	}

	expect := func(path, want string) {
		t.Helper()
		if got := footer(t, l.Page(path)); got != want {
			t.Errorf("%s has %q, want %q", path, got, want)
		}
	}
	l.Home(false)
	for path, want := range map[string]string{
		"/":                            "BookOrbit, Briefing, Home Assistant, Pocket Casts, Stremio, YouTube",
		"/hn":                          "Hacker News, Ranking",
		"/front?day=2026-01-31":        "Hacker News, Ranking",
		"/reddit":                      "Ranking, Reddit",
		"/r/one":                       "Ranking, Reddit",
		"/feeds":                       "Feeds, Ranking",
		"/youtube":                     "Ranking, YouTube",
		"/channel/one":                 "Ranking, YouTube",
		"/queue/playlist":              "YouTube",
		"/queue/youtube":               "YouTube",
		"/playlist?list=y":             "YouTube",
		"/podcasts":                    "Pocket Casts, Ranking",
		"/podcasts/" + apptest.UUID(1): "Pocket Casts, Ranking",
		"/queue/in-progress":           "Pocket Casts",
		"/queue/unplayed":              "Pocket Casts",
		"/queue/podcast":               "Pocket Casts",
		"/lists/92":                    "Pocket Casts",
		"/books":                       "BookOrbit",
		"/books/1":                     "BookOrbit",
		"/queue/book":                  "BookOrbit",
		"/tv":                          "Stremio",
		"/queue/stremio":               "Stremio",
		"/saved":                       "Karakeep, Pocket Casts",
		"/saved/hn":                    "Karakeep",
		"/saved/karakeep":              "Karakeep",
		"/saved/podcast":               "Pocket Casts",
		"/saved/unsorted":              "Karakeep",
		"/lists/91":                    "Karakeep",
		"/queue":                       "BookOrbit, Pocket Casts, Stremio, YouTube",
	} {
		expect(path, want)
	}
	if page := l.Page("/search?q=story"); strings.Contains(page, "<footer>") {
		t.Error("Search has a footer")
	}
	if names, _ := serviceCards(l.Page("/settings")); len(names) != 10 {
		t.Errorf("Settings has %q", names)
	}

	change(t, l, func(p *store.Preferences) { p.Briefing, p.Ranking = false, false })
	expect("/", "BookOrbit, Home Assistant, Pocket Casts, Stremio, YouTube")
	expect("/hn", "Hacker News")
	expect("/reddit", "Reddit")
}
