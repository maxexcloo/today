package web_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/store"
)

func TestVideosShowTheirLength(t *testing.T) {
	l := apptest.WithLists(t)
	l.YouTube.Entries["first"], l.YouTube.Entries["second"] = "elsewhere", "live"
	l.YouTube.Lengths = map[string]string{"video": "PT12M34S", "elsewhere": "PT1H2M3S", "live": "P0D"}
	l.Sync(false)
	l.Watch("2", "later")
	if err := l.App.YouTube.ReadLengths(t.Context()); err != nil {
		t.Fatal(err)
	}
	own, away := `<span class="length">13 Min,</span>`, `<span class="length">1 Hr 2 Min,</span>`
	ownStamp, awayStamp := `<span class="stamp" aria-label="13 Min">12:34</span>`, `<span class="stamp" aria-label="1 Hr 2 Min">1:02:03</span>`
	for path, want := range map[string]struct{ meta, stamp []string }{
		"/youtube":                            {[]string{own}, []string{ownStamp}},
		"/queue":                              {[]string{own, away}, []string{ownStamp, awayStamp}},
		"/queue/youtube":                      {[]string{own, away}, []string{ownStamp, awayStamp}},
		l.ListOf("youtube", "mine").Address(): {[]string{away}, []string{awayStamp}},
		"/search?q=elsewhere":                 {[]string{away}, []string{awayStamp}},
	} {
		for _, view := range []string{"cards", "list", "thumbnails"} {
			request := httptest.NewRequest(http.MethodGet, path, nil)
			for _, name := range []string{"view-queue", "view-youtube", "view-saved"} {
				request.AddCookie(&http.Cookie{Name: name, Value: view})
			}
			response := httptest.NewRecorder()
			l.Handler().ServeHTTP(response, request)
			page := response.Body.String()
			checkMarkup(t, path+" as "+view, page)
			expected, class := want.meta, `class="length"`
			if view == "thumbnails" {
				expected, class = want.stamp, `class="stamp"`
			}
			for _, each := range expected {
				if strings.Count(page, each) != 1 {
					t.Errorf("%s as %s has no %s", path, view, each)
				}
			}
			if n := strings.Count(page, class); n != len(expected) {
				t.Errorf("%s as %s has %d %s", path, view, n, class)
			}
		}
	}
	for path, want := range map[string]map[string]int{"/api/queue": {"A video": 754, "elsewhere": 3723, "live": 0}, "/api/search?q=elsewhere": {"elsewhere": 3723}} {
		var answer struct {
			Items []struct {
				Title    string
				Duration int
			}
		}
		if err := json.Unmarshal([]byte(l.Page(path)), &answer); err != nil || len(answer.Items) != len(want) {
			t.Errorf("%s: got %+v, %v", path, answer, err)
		}
		for _, i := range answer.Items {
			if i.Duration != want[i.Title] {
				t.Errorf("%s: got %+v", path, i)
			}
		}
	}
	// A story linking to the same video has no length, as most don't.
	if i, err := l.Store.Keep(t.Context(), store.Item{Source: "hn", ExternalID: "9", Title: "A link", URL: store.VideoURL("video")}); err != nil || i.Length != 0 {
		t.Errorf("got %+v, %v", i, err)
	}
}

func TestPlaylistedVideosStartLiked(t *testing.T) {
	likes := regexp.MustCompile(`data-on="1" aria-pressed="(true|false)" title="Like"`)
	for _, test := range []struct {
		name, path string
		form       url.Values
		want       int
	}{
		{"Like off", "/item/0/rating", url.Values{"value": {"0"}}, 0},
		{"Dislike", "/item/0/rating", url.Values{"value": {"-1"}}, -1},
		{"another playlist", "/item/0/lists", url.Values{"add": {"other"}}, 1},
		{"out of it", "/item/0/lists", url.Values{"remove": {"mine"}}, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			l := apptest.WithLists(t)
			l.YouTube.Others, l.YouTube.Holders = []string{"other"}, map[string]string{"entry": "mine"}
			l.YouTube.Entries["entry"] = "elsewhere"
			l.Sync(false)
			for _, path := range []string{"/queue", "/queue/youtube", "/search?q=elsewhere", l.ListOf("youtube", "mine").Address()} {
				if found := likes.FindAllStringSubmatch(l.Page(path), -1); len(found) != 1 || found[0][1] != "true" {
					t.Errorf("%s: got %q", path, found)
				}
			}
			if n := l.Count(`SELECT COUNT(*) FROM items`); n != 2 {
				t.Fatalf("showing it made %d items", n)
			}
			form := url.Values{"source": {"youtube"}, "url": {store.VideoURL("elsewhere")}}
			for name, values := range test.form {
				form.Set(name, values[0])
				if name != "value" {
					form.Set(name, apptest.Itoa(l.ListOf("youtube", values[0]).ID))
				}
			}
			l.Presses(test.path, form)
			for range 3 {
				l.Rated(3, test.want)
				l.Sync(false)
			}
			if out := len(l.YouTube.Entries) == 0; out != (test.name == "out of it") {
				t.Errorf("got %v", l.YouTube.Entries)
			}
			l.Unrated()
		})
	}
}

func TestMovingToAPlaylistKeepsALikeTakenBack(t *testing.T) {
	l := apptest.WithLists(t)
	l.YouTube.Others, l.YouTube.Holders = []string{"other"}, map[string]string{"entry": "mine"}
	l.YouTube.Entries["entry"] = "video"
	l.Sync(false)
	l.Rated(2, 1)
	l.Presses("/item/2/rating", url.Values{"value": {"0"}})
	l.Presses("/item/2/move", url.Values{"from": {apptest.Itoa(l.ListOf("youtube", "mine").ID)}, "to": {apptest.Itoa(l.ListOf("youtube", "other").ID)}})
	for range 2 {
		l.Rated(2, 0)
		l.Sync(false)
	}
	l.Unrated()
}
