package web_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
)

func TestCardsDoNotCarryEveryPlaylist(t *testing.T) {
	l := apptest.WithLists(t)
	for n := range 40 {
		l.YouTube.Others = append(l.YouTube.Others, fmt.Sprint("playlist-", n))
	}
	for n := range 20 {
		if err := l.Store.Save(t.Context(), store.Item{Source: "youtube", ExternalID: fmt.Sprint("v", n), Title: fmt.Sprint("Video ", n), URL: store.VideoURL(fmt.Sprint("v", n)), At: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	l.Sync(false)
	page := withoutBar(l.Page("/youtube"))
	_, main, _ := strings.Cut(page, "<main")
	if strings.Count(main, `popovertarget="lists-`) != 21 || strings.Contains(main, "playlist-7") {
		t.Errorf("got %s", main)
	}
	if found := l.Menu("/item/2/lists"); strings.Count(found, "<button") != 41 {
		t.Errorf("got %s", found)
	}
}

func TestEpisodesMenuHasOnlyWhatHoldsIt(t *testing.T) {
	l := apptest.WithPodcasts(t)
	l.Casts.Playlists = []integration.Object{
		{"uuid": apptest.UUID(200), "title": "Mine", "manual": true, "episodes": []integration.Object{{"episode": apptest.UUID(1), "podcast": apptest.UUID(100), "title": "Episode 1"}}, "episodeOrder": []string{apptest.UUID(1)}},
		{"uuid": apptest.UUID(201), "title": "Other", "manual": true, "episodes": []integration.Object{}, "episodeOrder": []string{}},
	}
	l.Again(false)
	id := map[string]string{}
	for _, title := range []string{"Episode 1", "Episode 2"} {
		items, err := l.Items(t.Context(), "title = ?", title)
		if err != nil || len(items) != 1 {
			t.Fatalf("got %v, %v", items, err)
		}
		id[title] = apptest.Itoa(items[0].ID)
	}
	page := l.Page("/podcasts")
	checkMarkup(t, "/podcasts", page)
	if !strings.Contains(page, `<noscript><a class="on" href="/item/`+id["Episode 1"]+`/lists" title="Lists">`) || strings.Contains(page, "lists-"+id["Episode 2"]+`"`) {
		t.Errorf("got %s", page)
	}
	if found := l.Menu("/item/" + id["Episode 1"] + "/lists"); strings.Count(found, "<button") != 1 || !strings.Contains(found, `aria-pressed="true" title="Mine" disabled>`) {
		t.Errorf("got %s", found)
	}
	// It may have left them since its page was opened.
	if found := l.Menu("/item/" + id["Episode 2"] + "/lists"); strings.Contains(found, "<button") || !strings.Contains(found, "No playlist holds this now.") {
		t.Errorf("got %s", found)
	}
}

func TestListsWithoutAScript(t *testing.T) {
	l := withSaved(t)
	send := func(method, path, from string, form url.Values) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		request.Header.Set("Referer", from)
		response := httptest.NewRecorder()
		l.Handler().ServeHTTP(response, request)
		return response
	}
	for path, want := range map[string]struct{ from, back, heading string }{
		"/item/1/lists": {"http://example.com/saved?sort=old", "/saved?sort=old#1", "Add to List: A story"},
		"/item/2/lists": {"http://example.com/youtube", "/youtube#2", "Playlists: A video"},
		"/item/3/lists": {"https://elsewhere.example/podcasts", "/#3", "Lists: Episode"},
		"/item/0/lists?" + url.Values{"source": {"feed"}, "url": {savedPost}}.Encode(): {"http://example.com/saved/reddit", "/saved/reddit", "Add to List: away"},
	} {
		page := send(http.MethodGet, path, want.from, nil).Body.String()
		checkMarkup(t, path, page)
		for _, part := range []string{`<a href="` + want.back + `">Back</a>`, `<h1 class="unseen">` + want.heading, `<header>`} {
			if !strings.Contains(page, part) {
				t.Errorf("%s has no %s in %s", path, part, page)
			}
		}
	}
	mine := apptest.Itoa(l.ListOf("karakeep", "mine").ID)
	for back, want := range map[string]string{"/saved?sort=old": "/saved?sort=old#1", "https://elsewhere.example/": "/#1", "//elsewhere.example/": "/#1", "/%2Felsewhere.example": "/#1", "": "/#1"} {
		if got := send(http.MethodPost, "/item/1/lists", "", url.Values{"add": {mine}, "back": {back}}).Header().Get("Location"); got != want {
			t.Errorf("%q leads to %q, want %q", back, got, want)
		}
	}
	for _, path := range []string{"/item/999/lists", "/item/0/lists", "/item/0/lists?source=feed&url=https%3A%2F%2Fexample.com%2Funknown"} {
		if code := l.Code(path); code != http.StatusNotFound {
			t.Errorf("%s: got %d", path, code)
		}
	}
}
