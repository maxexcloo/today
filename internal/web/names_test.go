package web_test

import (
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/store"
)

var searchPlace = regexp.MustCompile(`<a href="/search\?(?:in=([^&"]*)&amp;)?q=[^"]*"[^>]*>(?:<span><svg aria-hidden="true"><use href="#icon-([a-z]+)" /></svg>)?([^<]+)<`)

// Search calls each source what the sidebar does, and tells lists with the same name apart.
func TestSearchNamesPlacesAsTheSidebarDoes(t *testing.T) {
	l := apptest.WithPodcasts(t)
	for _, source := range []string{"book", "feed", "hn", "podcast", "reddit", "stremio", "youtube"} {
		if err := l.Store.Save(t.Context(), store.Item{Source: source, ExternalID: "word", Title: "A word", URL: "https://example.com/" + source, At: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	l.Do(`INSERT INTO lists (id, service, remote_id, title) VALUES (91, 'karakeep', 'k', 'Same'), (92, 'podcast', 'p', 'Same'), (93, 'youtube', 'y', 'Same')`)
	l.Do(`INSERT INTO entries (list_id, key, url, title, section, at, position) VALUES (91, 'a', 'https://example.com/a', 'A word', '', 1, 0),
		(92, 'b', 'https://example.com/podcast', 'A word', '', 1, 0), (93, 'c', 'https://example.com/youtube', 'A word', '', 1, 0)`)
	page := l.Page("/search?q=word")
	_, tools, _ := strings.Cut(page, `aria-label="Search In"`)
	tools, _, _ = strings.Cut(tools, "</nav>")
	var got []string
	for _, found := range searchPlace.FindAllStringSubmatch(tools, -1) {
		got = append(got, strings.TrimSpace(found[1]+" "+found[2]+" "+strings.TrimSpace(found[3])))
	}
	want := []string{"All", "book  BookOrbit", "podcast  Pocket Casts", "stremio  Stremio", "youtube  YouTube", "feed  Feeds", "hn  Hacker News", "reddit  Reddit", "saved  Saved",
		"hn-all  All of Hacker News", "91 karakeep Same", "92 podcast Same", "93 youtube Same"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}
