package web_test

import (
	"strings"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/store"
)

func TestMoreSkipsDaysWithoutAnything(t *testing.T) {
	l := apptest.New(t)
	l.SetMiniflux("http://127.0.0.1:1")
	today := store.Midnight(time.Now()).Add(time.Minute)
	day := func(ago int) string { return today.AddDate(0, 0, -ago).Format(time.DateOnly) }
	for _, source := range []string{"feed", "hn", "podcast", "reddit", "stremio", "youtube"} {
		for id, ago := range map[string]int{"new": 0, "read": 9, "old": 20} {
			if err := l.Store.Save(t.Context(), store.Item{Source: source, ExternalID: id, Title: id, URL: "https://example.com/" + id, Section: "One", At: today.AddDate(0, 0, -ago)}); err != nil {
				t.Fatal(err)
			}
		}
	}
	l.Do(`UPDATE items SET read = 1 WHERE external_id = 'read'`)
	for path, at := range map[string]string{"/": "/front?", "/feeds": "/feeds?", "/podcasts": "/podcasts?", "/reddit": "/reddit?", "/r/one": "/r/one?", "/tv": "/tv?", "/youtube": "/youtube?"} {
		for from, want := range map[string]string{
			path:                  `<a class="more" href="` + at + "day=" + day(9) + `">`,
			at + "day=" + day(9):  `<a class="more" href="` + at + "day=" + day(20) + `">`,
			at + "day=" + day(20): "",
			path + "?unread=1":    `<a class="more" href="` + at + "day=" + day(20) + `&amp;unread=1">`,
		} {
			if page := l.Page(from); want != "" && !strings.Contains(page, want) || want == "" && strings.Contains(page, `class="more"`) {
				t.Errorf("%s doesn't lead to %q", from, want)
			}
		}
	}
}

func TestEmptyPagesSayWhy(t *testing.T) {
	l := apptest.New(t)
	expect := func(path, title string) {
		t.Helper()
		if page := l.Page(path); !strings.Contains(page, "<h2>"+title+"</h2>") {
			t.Errorf("%s doesn't say %q", path, title)
		}
	}
	// Nothing was ever fetched.
	for path, title := range map[string]string{"/": "No Stories Yet", "/?top=homepage": "No Stories Yet", "/reddit": "No Stories Yet", "/feeds": "No Feed Stories", "/podcasts": "No Episodes Yet", "/tv": "No Episodes Yet", "/youtube": "No New Videos"} {
		expect(path, title)
		expect(strings.Replace(path+"?unread=1", "homepage?", "homepage&", 1), title)
	}
	if err := l.Store.Save(t.Context(), store.Item{Source: "hn", ExternalID: "1", Title: "A story", URL: "https://example.com", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	expect("/?top=homepage", "Nothing on the Homepage")
	l.Do(`UPDATE items SET read = 1`)
	expect("/?unread=1", "All Caught Up")
	expect("/?top=homepage&unread=1", "Nothing on the Homepage")
	if err := l.Store.SetHomepage(t.Context(), []string{"1"}); err != nil {
		t.Fatal(err)
	}
	expect("/?top=homepage&unread=1", "All Caught Up")
}
