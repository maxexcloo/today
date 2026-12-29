package web_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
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

const thumbs = `(?s)class="votes".*?title="Like"><svg aria-hidden="true"><use href="#icon-thumb-up".*?title="Dislike"><svg aria-hidden="true"><use href="#icon-thumb-down"`

func TestTilesHaveTheirActions(t *testing.T) {
	l := apptest.WithPodcasts(t)
	l.Again(false)
	l.Sync(false)
	votes := regexp.MustCompile(thumbs)
	if err := l.Store.Save(t.Context(), store.Item{Source: "youtube", ExternalID: "50", Title: "A queued video", URL: store.VideoURL("queued"), At: time.Now().AddDate(0, 0, -9)}); err != nil {
		t.Fatal(err)
	}
	l.Do(`UPDATE items SET watch = 'later' WHERE external_id = '50'`)
	names := regexp.MustCompile(`<span>(?:<span class="past">In </span>)?(\w+)`)
	for path, want := range map[string]struct{ picture, menu []string }{
		"/podcasts":       {[]string{"Play", "Queue"}, []string{"Play", "Queue", "Played", "Star"}},
		"/youtube":        {[]string{"Playlists"}, nil},
		"/queue/playlist": {[]string{"Playlists"}, []string{"Queue", "Move"}},
	} {
		page := inView(l.Test, path, "thumbnails")
		checkMarkup(t, path, page)
		tiles := tile.FindAllString(page, -1)
		if len(tiles) == 0 {
			t.Fatalf("%s has no tiles", path)
		}
		found := func(part string) (found []string) {
			for _, each := range names.FindAllStringSubmatch(part, -1) {
				found = append(found, each[1])
			}
			return found
		}
		for _, each := range tiles {
			picture, rest, _ := strings.Cut(each, `<div class="about">`)
			about, _, _ := strings.Cut(rest, "popover ")
			_, menu, _ := strings.Cut(rest, `class="menu options"`)
			menu, _, _ = strings.Cut(menu, "</div>")
			if !slices.Equal(found(picture), want.picture) || !slices.Equal(found(menu), want.menu) {
				t.Errorf("%s: got %q on the picture and %q in the menu", path, found(picture), found(menu))
			}
			if !votes.MatchString(about) || strings.Count(each, `class="votes"`) != 1 {
				t.Errorf("%s has no votes below the picture, or more: %s", path, each)
			}
			if strings.Contains(each, `class="dots"`) != (want.menu != nil) || strings.Contains(each, `class="menu options"`) != (want.menu != nil) {
				t.Errorf("%s has an empty menu, or none: %s", path, each)
			}
		}
	}
}

func TestOnlyListsHaveArrows(t *testing.T) {
	l := apptest.WithLists(t)
	l.Sync(false)
	const arrow = `#icon-like"`
	if page := l.Page("/"); !strings.Contains(page, arrow) || regexp.MustCompile(thumbs).MatchString(page) {
		t.Errorf("Hacker News: got %s", page)
	}
	if page := inList(l, "/youtube"); !strings.Contains(page, arrow) || regexp.MustCompile(thumbs).MatchString(page) {
		t.Errorf("a list: got %s", page)
	}
	request := httptest.NewRequest(http.MethodGet, "/youtube", nil)
	request.AddCookie(&http.Cookie{Name: "view-youtube", Value: "cards"})
	response := httptest.NewRecorder()
	l.Handler().ServeHTTP(response, request)
	if page := response.Body.String(); !strings.Contains(page, `class="card `) || strings.Contains(page, arrow) || !regexp.MustCompile(thumbs).MatchString(page) {
		t.Errorf("cards: got %s", page)
	}
}

func TestVideosHaveOnePlaylistMenu(t *testing.T) {
	l := apptest.WithLists(t)
	l.YouTube.Others = []string{"fixed"}
	l.Sync(false)
	l.Do(`UPDATE lists SET editable = 0 WHERE title = 'fixed'`)
	mine := apptest.Itoa(l.ListOf("youtube", "mine").ID)
	menu := regexp.MustCompile(`(?s)<div popover id="lists-2".*?</div>`)
	expect := func(listed, queued bool) {
		t.Helper()
		for _, view := range []string{"cards", "list", "thumbnails"} {
			request := httptest.NewRequest(http.MethodGet, "/youtube", nil)
			request.AddCookie(&http.Cookie{Name: "view-youtube", Value: view})
			response := httptest.NewRecorder()
			l.Handler().ServeHTTP(response, request)
			page := response.Body.String()
			checkMarkup(t, view, page)
			choice := `name="add" value="` + mine + `"`
			if listed {
				choice = `name="remove" value="` + mine + `"`
			}
			found := menu.FindString(page)
			if strings.Count(found, "<button") != 2 || strings.Contains(found, "Today") || strings.Contains(found, "behind-queue") || strings.Contains(found, "/watch") {
				t.Errorf("%s: got %s", view, found)
			}
			for _, want := range []string{`action="/item/2/lists"`, choice, `title="fixed" disabled>`} {
				if !strings.Contains(found, want) {
					t.Errorf("%s has no %s in %s", view, want, found)
				}
			}
			if strings.Count(page, `popovertarget="lists-2"`) != 1 || !strings.Contains(page, fmt.Sprintf(`popovertarget="lists-2" aria-pressed="%t" title="Playlists"`, listed)) {
				t.Errorf("%s: the button is wrong in %s", view, page)
			}
			// One queued before YouTube was connected has Queue too, to take it out.
			if strings.Contains(page, `data-on="later" aria-pressed="true" title="Queue"`) != queued {
				t.Errorf("%s: Queue is wrong in %s", view, page)
			}
			for _, not := range []string{`title="Lists"`, `title="Save"`, "Watched"} {
				if _, article, _ := strings.Cut(page, "<article"); strings.Contains(article, not) {
					t.Errorf("%s has %s", view, not)
				}
			}
		}
	}
	expect(false, false)
	l.Watch("2", "later")
	expect(false, true)
	l.Presses("/item/2/lists", url.Values{"add": {mine}})
	expect(true, true)
	l.Watch("2", "")
	expect(true, false)
	l.Presses("/item/2/lists", url.Values{"remove": {mine}})
	expect(false, false)

	// With no playlists there is no menu, and without YouTube there is Queue instead.
	l.Do(`DELETE FROM lists WHERE service = 'youtube'`)
	page := l.Page("/youtube")
	checkMarkup(t, "/youtube", page)
	if strings.Contains(page, "lists-2") || strings.Contains(page, `class="quick"`) || strings.Contains(page, `data-on="later"`) {
		t.Errorf("without playlists: got %s", page)
	}
	l.Do(`DELETE FROM settings WHERE name = 'youtube-token'`)
	page = l.Page("/youtube")
	checkMarkup(t, "/youtube", page)
	if !strings.Contains(page, `data-on="later" aria-pressed="false" title="Queue"`) || strings.Contains(page, "lists-2") || strings.Contains(page, `class="dots"`) {
		t.Errorf("without YouTube: got %s", page)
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
		if page := inView(l.Test, path, "thumbnails"); !strings.Contains(page, `<div class="grid`) || strings.Contains(page, square) != want {
			t.Errorf("%s: got %s", path, page)
		}
	}
	l.Watch("2", "later")
	if page := l.Page("/queue"); strings.Count(page, `class="tile `) != 3 || strings.Contains(page, square) {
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
