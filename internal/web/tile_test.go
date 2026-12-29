package web_test

import (
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"golang.org/x/net/html"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/store"
	"github.com/maxexcloo/today/internal/web"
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

// withoutBar is a page without the bar for several items, which has the lists once.
func withoutBar(page string) string {
	before, _, _ := strings.Cut(page, `<form id="edit"`)
	return before
}

// noscript finds what is there only without scripts.
var noscript = regexp.MustCompile(`(?s)<noscript>.*?</noscript>`)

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
		tiles := tile.FindAllString(noscript.ReplaceAllString(page, ""), -1)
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

func TestEveryViewHasThumbs(t *testing.T) {
	l := apptest.WithLists(t)
	l.Sync(false)
	for path, page := range map[string]string{"/hn": l.Page("/hn"), "a list": inList(l, "/youtube"), "cards": inView(l, "/youtube", "cards")} {
		if !regexp.MustCompile(thumbs).MatchString(page) {
			t.Errorf("%s: got %s", path, page)
		}
	}
}

func TestVideosHaveOnePlaylistMenu(t *testing.T) {
	l := apptest.WithLists(t)
	l.YouTube.Others = []string{"fixed"}
	l.Sync(false)
	l.Do(`UPDATE lists SET editable = 0 WHERE title = 'fixed'`)
	mine := apptest.Itoa(l.ListOf("youtube", "mine").ID)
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
			found := l.Menu("/item/2/lists")
			if strings.Count(found, "<button") != 2 || strings.Contains(found, "Today") || strings.Contains(found, "behind-queue") || strings.Contains(found, "/watch") {
				t.Errorf("%s: got %s", view, found)
			}
			for _, want := range []string{`action="/item/2/lists"`, choice, `title="fixed" disabled>`} {
				if !strings.Contains(found, want) {
					t.Errorf("%s has no %s in %s", view, want, found)
				}
			}
			if strings.Contains(withoutBar(page), `value="`+mine+`"`) || !strings.Contains(page, `href="/item/2/lists" title="Playlists">`) || strings.Count(page, `popovertarget="lists-2"`) != 1 || !strings.Contains(page, fmt.Sprintf(`popovertarget="lists-2" aria-pressed="%t" title="Playlists"`, listed)) {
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
	for path, group := range map[string]string{"/hn": "hn", "/reddit": "reddit", "/saved": "saved", "/search?q=a": "saved"} {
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
	const font, forGood, again = "/static/inter-4.1.woff2", "max-age=31536000, immutable", "no-cache"
	caches := map[string]string{font: forGood}
	head, _, _ := strings.Cut(l.Page("/"), "</head>")
	links := regexp.MustCompile(`(?:href|src)="(/static/[^"]+)"`).FindAllStringSubmatch(head, -1)
	if len(links) != 8 {
		t.Errorf("got %q", links)
	}
	for _, link := range links {
		if link[1] == font { // Its name has its version, and the styles ask for it by that.
			continue
		}
		path, version, _ := strings.Cut(link[1], "?v=")
		if !regexp.MustCompile(`^[0-9a-f]{12}$`).MatchString(version) {
			t.Errorf("%s has no version", link[1])
		}
		// An address from before a deploy has what is there now, which mustn't be kept by it.
		caches[link[1]], caches[path], caches[path+"?v=000000000000"] = forGood, again, again
	}
	tags := map[string]string{}
	for address, cache := range caches {
		first := get(address, "")
		tag := first.Header().Get("ETag")
		if first.Code != http.StatusOK || !regexp.MustCompile(`^"[0-9a-f]{64}"$`).MatchString(tag) || first.Header().Get("Cache-Control") != cache {
			t.Errorf("%s: got %d, %v", address, first.Code, first.Header())
		}
		path, _, _ := strings.Cut(address, "?")
		if other := tags[path]; other != "" && other != tag {
			t.Errorf("%s: got %s and %s", path, tag, other)
		}
		tags[path] = tag
		if again := get(address, tag); again.Code != http.StatusNotModified || again.Body.Len() != 0 {
			t.Errorf("%s: got %d again", address, again.Code)
		}
		if changed := get(address, `"other"`); changed.Code != http.StatusOK {
			t.Errorf("%s: got %d for another version", address, changed.Code)
		}
	}
	if missing := get("/static/missing.css?v=000000000000", ""); missing.Code != http.StatusNotFound || missing.Header().Get("ETag") != "" {
		t.Errorf("got %d, %v", missing.Code, missing.Header())
	}
	if !strings.Contains(head, `<link rel="preload" href="`+font+`" as="font" type="font/woff2" crossorigin />`) {
		t.Error("the font isn't loaded early")
	}
}

func TestAddressesChangeWithTheirFiles(t *testing.T) {
	l := apptest.New(t)
	root := os.DirFS(apptest.Root(t))
	style := func(content string) string {
		files := fstest.MapFS{}
		for _, pattern := range []string{"static/*", "templates/*"} {
			names, err := fs.Glob(root, pattern)
			if err != nil {
				t.Fatal(err)
			}
			for _, name := range names {
				data, err := fs.ReadFile(root, name)
				if err != nil {
					t.Fatal(err)
				}
				files[name] = &fstest.MapFile{Data: data}
			}
		}
		files["static/today.css"] = &fstest.MapFile{Data: []byte(content)}
		response := httptest.NewRecorder()
		web.New(web.Options{Files: files, Registry: l.App.Registry, Store: l.Store}).ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/", nil))
		return regexp.MustCompile(`/static/today\.css\?v=\w+`).FindString(response.Body.String())
	}
	before, same, after := style("a{}"), style("a{}"), style("b{}")
	if before == "" || before != same || before == after {
		t.Errorf("got %q, %q and %q", before, same, after)
	}
}
