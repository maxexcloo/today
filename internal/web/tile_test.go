package web_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/html"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/store"
)

var tile = regexp.MustCompile(`(?s)<article [^>]*class="tile .*?</article>`)

// checkMarkup finds what a browser would put elsewhere than the page has it, and buttons for a menu that isn't there.
func checkMarkup(t *testing.T, path, page string) {
	t.Helper()
	var within string // The link or button that is open.
	ids, wanted := map[string]bool{}, map[string]bool{}
	for z := html.NewTokenizer(strings.NewReader(page)); ; {
		kind := z.Next()
		if kind == html.ErrorToken {
			break
		}
		token := z.Token()
		interactive := token.Data == "a" || token.Data == "button"
		if kind == html.EndTagToken && interactive {
			within = ""
		}
		if kind != html.StartTagToken && kind != html.SelfClosingTagToken {
			continue
		}
		if within != "" && (interactive || token.Data == "form" || token.Data == "div") {
			t.Errorf("%s has %s inside %s", path, token, within)
		}
		if interactive {
			within = token.String()
		}
		for _, a := range token.Attr {
			if a.Key == "id" {
				if ids[a.Val] {
					t.Errorf("%s has %q twice", path, a.Val)
				}
				ids[a.Val] = true
			} else if a.Key == "popovertarget" {
				wanted[a.Val] = true
			}
		}
	}
	for id := range wanted {
		if !ids[id] {
			t.Errorf("%s has no %q to open", path, id)
		}
	}
}

func TestTilesHaveTheirActions(t *testing.T) {
	l := apptest.WithPodcasts(t)
	l.Again(false)
	l.Sync(false)
	l.Watch("2", "later")
	for path, want := range map[string][]string{
		"/podcasts":       {">Play<", "Queue<", ">Played<", ">Like<", ">Dislike<", ">Star<"},
		"/youtube":        {"Queue<", ">Watched<", ">Like<", ">Dislike<", ">Save<", ">Lists<"},
		"/queue/playlist": {"Queue<", ">Watched<", ">Like<", ">Dislike<", ">Save<", ">Lists<", ">Move<"},
	} {
		page := l.Page(path)
		checkMarkup(t, path, page)
		tiles := tile.FindAllString(page, -1)
		if len(tiles) == 0 {
			t.Fatalf("%s has no tiles", path)
		}
		for _, each := range tiles {
			picture, rest, _ := strings.Cut(each, `<div class="about">`)
			_, menu, found := strings.Cut(rest, `class="menu options"`)
			if !found || strings.Count(picture, `data-on="later"`) != 1 || strings.Contains(picture, `class="play"`) != (path == "/podcasts") {
				t.Errorf("%s: got %s", path, each)
			}
			for _, name := range want {
				if !strings.Contains(menu, name) {
					t.Errorf("%s has no %q in %s", path, name, menu)
				}
			}
		}
	}
}

func TestTilesOfEverySourceAreValid(t *testing.T) {
	l, _ := testAddresses(t)
	for path, group := range map[string]string{"/": "hn", "/reddit": "reddit", "/saved": "saved", "/search?q=a": "saved"} {
		request := httptest.NewRequest(http.MethodGet, path, nil)
		request.AddCookie(&http.Cookie{Name: "view-" + group, Value: "thumbnails"})
		response := httptest.NewRecorder()
		l.Handler().ServeHTTP(response, request)
		page := response.Body.String()
		checkMarkup(t, path, page)
		if path == "/reddit" && !regexp.MustCompile(`(?s)class="menu options".*?class="comments"`).MatchString(page) {
			t.Errorf("%s has no Comments in %s", path, page)
		}
	}
}

func TestOnlyShowsHaveSquareThumbnails(t *testing.T) {
	l := apptest.WithPodcasts(t)
	l.Again(false)
	const square = `<div class="grid square">`
	l.Watch("3", "later")
	for path, want := range map[string]bool{"/podcasts": true, "/podcasts/" + apptest.UUID(100): true, "/queue/podcast": true, "/youtube": false} {
		if page := l.Page(path); !strings.Contains(page, `<div class="grid`) || strings.Contains(page, square) != want {
			t.Errorf("%s: got %s", path, page)
		}
	}
	l.Watch("2", "later")
	if page := l.Page("/queue"); strings.Count(page, `class="tile `) != 2 || strings.Contains(page, square) {
		t.Errorf("a mixed Queue: got %s", page)
	}
}

func TestFirstThumbnailsLoadAtOnce(t *testing.T) {
	l := apptest.New(t)
	for n := range 20 { // Over two days, each numbered from 1.
		if err := l.Store.Save(t.Context(), store.Item{Source: "youtube", ExternalID: fmt.Sprint(n), Title: "A video", URL: store.VideoURL(fmt.Sprint("v", n)), At: store.Midnight(time.Now()).Add(-time.Duration(n%2) * time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	tiles := tile.FindAllString(l.Page("/youtube"), -1)
	if len(tiles) != 20 {
		t.Fatalf("got %d", len(tiles))
	}
	for n, each := range tiles {
		if strings.Contains(each, `loading="lazy"`) != (n >= 12) {
			t.Errorf("%d: got %s", n, each)
		}
	}
}

func TestStaticFilesAreAskedForOnce(t *testing.T) {
	l := apptest.New(t)
	get := func(path, tag string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodGet, path, nil)
		request.Header.Set("If-None-Match", tag)
		response := httptest.NewRecorder()
		l.Handler().ServeHTTP(response, request)
		return response
	}
	const font = "/static/inter-4.1.woff2"
	seen := map[string]bool{}
	for path, cache := range map[string]string{"/static/today.css": "no-cache", "/static/today.js": "no-cache", font: "max-age=31536000, immutable"} {
		first := get(path, "")
		tag := first.Header().Get("ETag")
		if first.Code != http.StatusOK || !regexp.MustCompile(`^"[0-9a-f]{64}"$`).MatchString(tag) || seen[tag] || first.Header().Get("Cache-Control") != cache {
			t.Errorf("%s: got %d, %v", path, first.Code, first.Header())
		}
		seen[tag] = true
		if again := get(path, tag); again.Code != http.StatusNotModified || again.Body.Len() != 0 {
			t.Errorf("%s: got %d again", path, again.Code)
		}
		if changed := get(path, `"other"`); changed.Code != http.StatusOK {
			t.Errorf("%s: got %d for another version", path, changed.Code)
		}
	}
	if missing := get("/static/missing.css", ""); missing.Code != http.StatusNotFound || missing.Header().Get("ETag") != "" {
		t.Errorf("got %d, %v", missing.Code, missing.Header())
	}
	if !strings.Contains(l.Page("/"), `<link rel="preload" href="`+font+`" as="font" type="font/woff2" crossorigin />`) {
		t.Error("the font isn't loaded early")
	}
}
