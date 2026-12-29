package web_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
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

func TestStoriesAreFoundPastSkippedDays(t *testing.T) {
	l := apptest.New(t)
	today := store.Midnight(time.Now()).Add(time.Minute)
	day := func(ago int) string { return "day=" + today.AddDate(0, 0, -ago).Format(time.DateOnly) }
	ids := map[int]string{}
	for _, ago := range []int{0, 9, 20} {
		title := fmt.Sprint(ago)
		if err := l.Store.Save(t.Context(), store.Item{Source: "podcast", ExternalID: title, Title: title, URL: "https://example.com/" + title, At: today.AddDate(0, 0, -ago)}); err != nil {
			t.Fatal(err)
		}
		found, err := l.Items(t.Context(), "external_id = '"+title+"'")
		if err != nil || len(found) != 1 {
			t.Fatal(found, err)
		}
		ids[ago] = apptest.Itoa(found[0].ID)
	}
	l.Do(`UPDATE items SET watch = 'watched' WHERE external_id = '9'`)
	// Hide Read is turned on and off at a story, and the days stay those it is on. One played is only on its page
	// while it isn't hidden.
	for from, want := range map[string]string{
		day(20) + "&unread=1&from=100&at=" + ids[20]: day(20) + "&unread=1",
		day(20) + "&from=100&at=" + ids[20]:          day(20),
		day(9) + "&from=100&at=" + ids[9]:            day(9),
		day(9) + "&unread=1&at=" + ids[9]:            day(9) + "&unread=1",
	} {
		response := httptest.NewRecorder()
		l.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/podcasts?"+from, nil))
		if got := response.Header().Get("Location"); response.Code != http.StatusSeeOther || got != "/podcasts?"+want {
			t.Errorf("%s: got %d to %s, want %s", from, response.Code, got, want)
		}
	}
	page := l.Page("/podcasts?" + day(9) + "&unread=1")
	if !strings.Contains(page, "All Caught Up") || !strings.Contains(page, `class="more" href="/podcasts?`+day(20)+`&amp;unread=1"`) {
		t.Error("A day that was all played doesn't lead on to the one before with something unread")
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
