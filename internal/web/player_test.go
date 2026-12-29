package web_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/maxexcloo/today/internal/apptest"
)

func TestPlayOnEpisodes(t *testing.T) {
	l := apptest.WithPodcasts(t)
	l.Casts.Set(1, "playedUpTo", 754)
	l.Again(false)
	l.Watch("3", "later")
	const play = `<a class="play" href="https://pca.st/episode/`
	want := play + apptest.UUID(1) + `" target="_blank" rel="noopener noreferrer" title="Play" data-audio="https://audio.example/1.mp3" data-episode="3" data-length="3720" data-position="754" data-show="A Show" data-title="Episode 1">`
	for _, path := range []string{"/podcasts", "/podcasts?view=cards", "/podcasts?view=list", "/podcasts/" + apptest.UUID(100), "/queue", "/queue/up-next", "/queue/in-progress", "/queue/unplayed", "/search?q=episode"} {
		request := httptest.NewRequest(http.MethodGet, path, nil)
		if address, view, chosen := strings.Cut(path, "?view="); chosen {
			request = httptest.NewRequest(http.MethodGet, address, nil)
			request.AddCookie(&http.Cookie{Name: "view-podcast", Value: view})
		}
		response := httptest.NewRecorder()
		l.Handler().ServeHTTP(response, request)
		if page := response.Body.String(); !strings.Contains(page, want) {
			t.Errorf("%s has no Play in %s", path, page)
		}
	}
	for _, path := range []string{"/", "/youtube", "/podcasts", "/settings", "/search"} {
		page := l.Page(path)
		if strings.Count(page, `<section id="player" class="player" aria-label="Player" hidden>`) != 1 || strings.Contains(page, "<audio src") {
			t.Errorf("%s: the player isn't there and closed in %s", path, page)
		}
		if strings.Contains(page, play) != (path == "/podcasts") {
			t.Errorf("%s: got %s", path, page)
		}
	}
}

func TestUnsafeAudioIsNotPlayed(t *testing.T) {
	l := apptest.WithPodcasts(t)
	l.Again(false)
	for audio, want := range map[string]bool{
		"https://audio.example/1.mp3?a=b&c=d": true,
		"HTTPS://audio.example/1.mp3":         true,
		"":                                    false,
		"//audio.example/1.mp3":               false,
		"/item/3/read":                        false,
		"http://audio.example/1.mp3":          false,
		"https:///1.mp3":                      false,
		"https:audio.example/1.mp3":           false,
		"https://me:secret@audio.example/1":   false,
		"https://audio.example/\n1.mp3":       false,
		"javascript:alert(1)":                 false,
		"data:audio/mpeg;base64,AAAA":         false,
		"blob:https://audio.example/1":        false,
	} {
		l.Do(`UPDATE episodes SET audio = ? WHERE item_id = 3`, audio)
		if page := l.Page("/podcasts"); strings.Contains(page, `data-episode="3"`) != want || !strings.Contains(page, "Episode 1") {
			t.Errorf("%q: got %s", audio, page)
		}
	}
}

func TestAudioIsAllowedFromAnyHTTPSHost(t *testing.T) {
	l := apptest.New(t)
	response := httptest.NewRecorder()
	l.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/podcasts", nil))
	policy := response.Header().Get("Content-Security-Policy")
	// Reddit's videos are passed on from here.
	if !strings.HasSuffix(policy, "; media-src 'self' https:") || !strings.HasPrefix(policy, "default-src 'self';") {
		t.Errorf("got %q", policy)
	}
}

func TestPositionIsKept(t *testing.T) {
	l := apptest.WithPodcasts(t)
	l.Again(false)
	l.Watch("3", "later")
	l.Presses("/item/3/position", url.Values{"position": {"125"}})
	if i := l.Item(3); i.Position != 125 || i.Watch != "later" {
		t.Errorf("got %+v", i)
	}
	if got := l.Page("/item/3/position"); got != `{"position":125}` {
		t.Errorf("got %s", got)
	}
	for _, form := range []url.Values{{}, {"position": {"-1"}}, {"position": {"1.5"}}, {"position": {"99999999999"}}, {"position": {"5"}, "ended": {"yes"}}} {
		if code := l.Post("/item/3/position", form); code != http.StatusBadRequest {
			t.Errorf("%v: got %d", form, code)
		}
	}
	for _, id := range []string{"0", "1", "2", "99", "x"} { // A story, a video, and none.
		if code := l.Post("/item/"+id+"/position", url.Values{"position": {"5"}, "ended": {"1"}}); code != http.StatusNotFound {
			t.Errorf("item %s: got %d", id, code)
		}
		if code := l.Code("/item/" + id + "/position"); code != http.StatusNotFound {
			t.Errorf("item %s: got %d", id, code)
		}
	}
	if i := l.Item(3); i.Position != 125 || l.Item(2).Watch != "" || l.Count(`SELECT COUNT(*) FROM unsent WHERE kind = 'position'`) != 1 {
		t.Errorf("got %+v", i)
	}

	l.Presses("/item/3/position", url.Values{"position": {"3720"}, "ended": {"1"}})
	if i := l.Item(3); i.Position != 3720 || i.Watch != "watched" || strings.Contains(l.Page("/queue"), "Episode 1") {
		t.Errorf("got %+v", i)
	}
}
