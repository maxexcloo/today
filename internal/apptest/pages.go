package apptest

import (
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// CardTitle finds the title of each story on a page.
var CardTitle = regexp.MustCompile(`class="title"[^>]*>([^<]*)<`)

// Sidebar finds the sidebar.
var Sidebar = regexp.MustCompile(`(?s)<nav aria-label="(?:Sources|Queue|Saved)">.*?</nav>`)

var sidebarPage = regexp.MustCompile(`<a [^>]*href="(/(?:channel|podcasts)/[^"]+)"[^>]*>([^<]+) <small(?: class="zero")?>(\d+)</small>`)

// Page is what an address shows.
func (t *Test) Page(path string) string {
	response := httptest.NewRecorder()
	t.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
	return response.Body.String()
}

// Menu is what the script gets to fill in an item's menu of lists.
func (t *Test) Menu(path string) string {
	t.Helper()
	request := httptest.NewRequest(http.MethodGet, path, nil)
	request.Header.Set("Sec-Fetch-Dest", "empty")
	response := httptest.NewRecorder()
	t.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("%s: got %d", path, response.Code)
	}
	return response.Body.String()
}

// Code is the status an address gives.
func (t *Test) Code(path string) int {
	response := httptest.NewRecorder()
	t.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
	return response.Code
}

// Post sends a form, and gives the status.
func (t *Test) Post(path string, form url.Values) int {
	request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response := httptest.NewRecorder()
	t.Handler().ServeHTTP(response, request)
	return response.Code
}

// Find gives the titles on a search's page.
func (t *Test) Find(q, in string) []string {
	t.Helper()
	response := httptest.NewRecorder()
	t.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/search?"+url.Values{"q": {q}, "in": {in}}.Encode(), nil))
	if response.Code != http.StatusOK {
		t.Fatalf("%q: got %d", q, response.Code)
	}
	var titles []string
	for _, found := range CardTitle.FindAllStringSubmatch(response.Body.String(), -1) {
		titles = append(titles, found[1])
	}
	return titles
}

// Under are the channels and shows in the page's sidebar, each once, with their unread counts.
func Under(page string) (places []string) {
	for _, m := range sidebarPage.FindAllStringSubmatch(Sidebar.FindString(page), -1) {
		if p := m[1] + " " + html.UnescapeString(m[2]) + " " + m[3]; !slices.Contains(places, p) {
			places = append(places, p)
		}
	}
	return places
}

// ExpectUnder checks the channels and shows in an address's sidebar.
func (t *Test) ExpectUnder(path string, want ...string) {
	t.Helper()
	if got := Under(t.Page(path)); !slices.Equal(got, want) {
		t.Errorf("%s lists %q, want %q", path, got, want)
	}
}

// Presses sends a form that must work.
func (t *Test) Presses(path string, form url.Values) {
	t.Helper()
	if code := t.Post(path, form); code != http.StatusSeeOther {
		t.Fatalf("%s: got %d", path, code)
	}
}

// Watch sets whether an item is in Queue.
func (t *Test) Watch(id, value string) {
	t.Helper()
	if code := t.Post("/item/"+id+"/watch", url.Values{"value": {value}}); code != http.StatusSeeOther {
		t.Fatalf("got %d", code)
	}
}

// Mark presses Save on item 1, or off with "0".
func (t *Test) Mark(value string) {
	t.Helper()
	if code := t.Post("/item/1/save", url.Values{"value": {value}}); code != http.StatusSeeOther {
		t.Fatalf("got %d", code)
	}
}

// Press adds the story to its list and the video to its playlist, or removes them.
func (t *Test) Press(name string) {
	t.Helper()
	for id, service := range map[string]string{"1": "karakeep", "2": "youtube"} {
		lists, err := t.Lists(t.Context(), "service = ? AND title = 'mine'", service)
		if err != nil {
			t.Fatal(err)
		}
		if code := t.Post("/item/"+id+"/lists", url.Values{name: {Itoa(lists[0].ID)}}); code != http.StatusSeeOther {
			t.Fatalf("got %d", code)
		}
	}
}

// Tell presses a button's address and waits until Miniflux was tried.
func (t *Test) Tell(path, value string) {
	t.Helper()
	if code := t.Post(path, url.Values{"value": {value}}); code != http.StatusSeeOther {
		t.Fatalf("%s: got %d", path, code)
	}
	t.App.Miniflux.Send()
}
