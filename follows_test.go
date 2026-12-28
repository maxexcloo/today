package main

import (
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

var sidebarPage = regexp.MustCompile(`<a [^>]*href="(/(?:channel|podcasts)/[^"]+)"[^>]*>([^<]+) <small>(\d+)</small>`)

// under are the channels and shows in the page's sidebar, each once, with their unread counts.
func under(page string) (places []string) {
	for _, m := range sidebarPage.FindAllStringSubmatch(sidebar.FindString(page), -1) {
		if p := m[1] + " " + html.UnescapeString(m[2]) + " " + m[3]; !slices.Contains(places, p) {
			places = append(places, p)
		}
	}
	return places
}

func (t listsTest) expectUnder(path string, want ...string) {
	t.Helper()
	if got := under(t.page(path)); !slices.Equal(got, want) {
		t.Errorf("%s lists %q, want %q", path, got, want)
	}
}

func (t listsTest) code(path string) int {
	response := httptest.NewRecorder()
	t.app.handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
	return response.Code
}

func feedOf(channel, title string) object {
	return object{"feed_url": channelFeed + channel, "title": title}
}

// testChannels has two channels of one title, one that was renamed and one with a title of its own,
// each with a video held from before channels were kept. The last has no entry left in Miniflux.
func testChannels(t *testing.T) (listsTest, *testMiniflux) {
	l, m := testSync(t)
	m.feeds = []object{feedOf("UCone", "Twins"), feedOf("UCtwo", "Twins"), feedOf("UCnew", "New Name"), feedOf("UCown", "Own Title"), {"feed_url": "https://example.com/feed", "title": "A feed"}}
	for n, v := range []struct{ channel, title string }{{"UCone", "Twins"}, {"UCtwo", "Twins"}, {"UCnew", "Old Name"}, {"", "Own Title"}, {"", "Twins"}} {
		id := int64(10 + n)
		link := videoURL(fmt.Sprint("v", id))
		if err := l.app.store.save(t.Context(), item{Source: "youtube", ExternalID: itoa(id), Title: fmt.Sprint("Video ", id), URL: link, Section: v.title, At: time.Now()}); err != nil {
			t.Fatal(err)
		}
		if v.channel != "" {
			m.entries[id] = &testEntry{url: link, status: "unread", changed: m.clock, feed: feedOf(v.channel, v.title)}
		}
	}
	l.do(`UPDATE settings SET value = '14' WHERE name = 'miniflux-entry'`)
	return l, m
}

func TestHeldVideosAreMatchedToChannels(t *testing.T) {
	l, m := testChannels(t)
	l.feeds(false)
	for external, want := range map[string]string{"10": "UCone", "11": "UCtwo", "12": "UCnew", "13": "UCown", "14": "", "2": ""} {
		items, err := l.app.store.items(t.Context(), "source = 'youtube' AND external_id = ?", external)
		if err != nil || len(items) != 1 || items[0].Channel != want {
			t.Errorf("video %s: got %+v, %v, want %q", external, items, err, want)
		}
	}
	l.expectUnder("/youtube", "/channel/UCnew New Name 1", "/channel/UCown Own Title 1", "/channel/UCone Twins 1", "/channel/UCtwo Twins 1")
	page := l.page("/channel/UCtwo")
	if !strings.Contains(page, "<title>Twins · Today</title>") || !strings.Contains(page, "Video 11") || strings.Contains(page, "Video 10") || !strings.Contains(page, `<a href="/channel/UCtwo">Twins</a>`) {
		t.Errorf("got %s", page)
	}

	// Old entries are gone over only once, and a new one names its channel itself.
	asked := m.asked
	m.entries[20] = &testEntry{url: videoURL("v20"), status: "unread", changed: m.clock, feed: feedOf("UCone", "Twins")}
	l.feeds(false)
	if m.asked-asked > 3 {
		t.Errorf("asked for entries %d more times", m.asked-asked)
	}
	if page := l.page("/channel/UCone"); !strings.Contains(page, "v20") {
		t.Errorf("got %s", page)
	}
}

func TestChannelsAreKeptUnlessTheirListIsWhole(t *testing.T) {
	l, m := testChannels(t)
	l.feeds(false)
	all := under(l.page("/youtube"))
	held := m.feeds
	m.feeds = nil
	l.feeds(false)
	l.expectUnder("/youtube", all...)
	m.down = true
	l.feeds(true)
	l.expectUnder("/youtube", all...)
	m.down, m.feeds = false, held[:2]
	l.feeds(false)
	l.expectUnder("/youtube", "/channel/UCone Twins 1", "/channel/UCtwo Twins 1")

	// A channel no longer followed keeps its page while a video from it is held.
	if code := l.code("/channel/UCown"); code != http.StatusOK {
		t.Errorf("got %d", code)
	}
	for _, path := range []string{"/channel/UCother", "/channel/twins", "/podcasts/" + uuid(1)} {
		if code := l.code(path); code != http.StatusNotFound {
			t.Errorf("%s: got %d", path, code)
		}
	}
}

func TestSubscriptionsAreListed(t *testing.T) {
	l := testLists(t)
	answer, code := `{"items":[{"snippet":{"title":"Their Title","resourceId":{"channelId":"UCone"}}},{"snippet":{"title":"No Feed","resourceId":{"channelId":"UCtwo"}}}]}`, 200
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(code)
		fmt.Fprint(w, answer)
	}))
	defer server.Close()
	youtubeAPI = server.URL // testLists puts back the real one.
	m := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/categories":
			fmt.Fprint(w, `[{"id":7,"title":"`+subscriptionsCat+`"}]`)
		case r.Method == http.MethodGet:
			json.NewEncoder(w).Encode([]object{feedOf("UCone", "Feed Title"), feedOf("UCadded", "Added in Miniflux")})
		}
	}))
	defer m.Close()
	l.app.miniflux = &miniflux{client: m.Client(), url: m.URL}
	if err := l.app.readChannels(t.Context()); err != nil {
		t.Fatal(err)
	}
	want := []string{"/channel/UCadded Added in Miniflux 0", "/channel/UCtwo No Feed 0", "/channel/UCone Their Title 0"}
	for _, each := range []struct {
		answer string
		code   int
	}{{answer, 200}, {`{"items":[]}`, 200}, {``, 500}, {`{"items":[{"snippet":{}},{"snippet":{"title":"Their Title","resourceId":{"channelId":"UCone"}}}]}`, 200}} {
		answer, code = each.answer, each.code
		l.app.readSubscriptions(t.Context())
		l.expectUnder("/youtube", want...)
	}
}

func TestShowsAreListed(t *testing.T) {
	l := testPodcasts(t)
	l.casts.shows = []object{{"uuid": uuid(100), "title": "A Show"}, {"uuid": strings.ToUpper(uuid(101)), "title": "quiet"}, {"uuid": userFiles, "title": "Files"}}
	l.again(false)
	quiet := "/podcasts/" + uuid(101)
	both := []string{"/podcasts/" + uuid(100) + " A Show 2", quiet + " quiet 0"}
	l.expectUnder("/podcasts", both...)
	page := l.page("/podcasts/" + uuid(100))
	if !strings.Contains(page, "<title>A Show · Today</title>") || strings.Count(page, "<article") != 2 || !strings.Contains(page, `<a href="/podcasts/`+uuid(100)+`">A Show</a>`) {
		t.Errorf("got %s", page)
	}
	if page := l.page(quiet); strings.Contains(page, "<article") || strings.Contains(page, `class="more"`) || !strings.Contains(page, "<title>quiet · Today</title>") {
		t.Errorf("got %s", page)
	}

	// Nothing wrong clears the list, nor a title.
	for _, each := range []struct {
		answer string
		code   int
	}{{`{}`, 0}, {`{"podcasts":null}`, 0}, {`{"podcasts":[]}`, 0}, {`[]`, 0}, {``, 500}, {`{"podcasts":[{"uuid":"` + uuid(101) + `","title":7},null,{"title":"No ID"}]}`, 0}} {
		l.casts.say("/user/podcast/list", each.answer, each.code)
		*l.due = podcastReadings{}
		l.app.syncPodcastsOnce(t.Context(), l.due)
		l.expectUnder("/podcasts", both...)
	}
	l.casts.say("/user/podcast/list", "", 0)
	l.casts.shows = l.casts.shows[1:]
	l.again(false)
	l.expectUnder("/podcasts", both[1])
	if got := under(l.page("/podcasts/" + uuid(100))); len(got) != 2 {
		t.Errorf("an unfollowed show's page lists %q", got)
	}
}

func TestChannelsAndShowsAreSortedByVisits(t *testing.T) {
	l, _ := testChannels(t)
	l.feeds(false)
	l.app.store.setSetting(t.Context(), "subreddits", "alpha beta")
	first := func(want string) {
		t.Helper()
		if got := under(l.page("/youtube")); !strings.HasPrefix(got[0], want) {
			t.Errorf("got %q, want %s first", got, want)
		}
	}
	first("/channel/UCnew")
	l.page("/channel/UCtwo?sort=new")
	l.page("/channel/UCtwo?from=100")
	first("/channel/UCtwo")
	if got := l.count(`SELECT SUM(count) FROM visits WHERE sub = 'youtube:UCtwo'`); got != 1 {
		t.Errorf("counted %d visits", got)
	}
	// Opened videos count too, on the channel with that ID alone.
	l.do(`INSERT INTO visits VALUES ('beta', ?, 5)`, time.Now().Format(time.DateOnly))
	l.do(`UPDATE items SET read = 1 WHERE external_id = '13'`)
	l.page("/channel/UCown")
	first("/channel/UCown")
	if page := l.page("/reddit"); strings.Index(page, "r/beta") > strings.Index(page, "r/alpha") {
		t.Error("a subreddit's visits were lost")
	}
}

func TestChannelPageOffersItsChoices(t *testing.T) {
	l, _ := testChannels(t)
	l.feeds(false)
	l.app.ai = &ai{}
	old := midnight(time.Now()).AddDate(0, 0, -30).Add(time.Hour)
	l.do(`UPDATE items SET at = ? WHERE external_id = '13'`, old.Unix())
	page := html.UnescapeString(l.page("/channel/UCown?unread=1"))
	for _, want := range []string{`href="/channel/UCown?sort=new&unread=1"`, `href="/channel/UCown" aria-label="Show Read"`, `class="more" href="/channel/UCown?day=` + old.Format(time.DateOnly) + `&unread=1"`, `<body class="thumbnails `} {
		if !strings.Contains(page, want) {
			t.Errorf("no %s in %s", want, page)
		}
	}
	page = l.page("/channel/UCown?day=" + old.Format(time.DateOnly))
	if !strings.Contains(page, "Video 13") || strings.Contains(page, `class="more"`) {
		t.Errorf("got %s", page)
	}
}

func TestListsFoldApart(t *testing.T) {
	l, _ := testChannels(t)
	l.feeds(false)
	for _, test := range []struct {
		path, cookie, fold string
		open               bool
	}{
		{"/youtube", "", "youtube", true},
		{"/youtube", "youtube=folded; podcast=open", "youtube", false},
		{"/youtube", "podcast=folded; queue-youtube=folded; all-youtube=folded", "youtube", true},
		{"/saved", "youtube=open", "all-youtube", false},
		{"/saved", "youtube=folded; all-youtube=open", "all-youtube", true},
	} {
		request := httptest.NewRequest(http.MethodGet, test.path, nil)
		request.Header.Set("Cookie", test.cookie)
		response := httptest.NewRecorder()
		l.app.handler().ServeHTTP(response, request)
		if match := regexp.MustCompile(`data-fold="` + test.fold + `" (open)?`).FindStringSubmatch(response.Body.String()); match == nil || (match[1] == "open") != test.open {
			t.Errorf("%s with %q: got %q", test.path, test.cookie, match)
		}
	}
}

func TestPlaylistEntriesLinkToTheirChannels(t *testing.T) {
	l := testLists(t)
	l.youtube.entries["one"] = "unheld"
	l.sync(false)
	link := func(want string) {
		t.Helper()
		for _, path := range []string{"/playlist?list=mine", "/queue", "/search?q=unheld"} {
			if page := html.UnescapeString(l.page(path)); !strings.Contains(page, `<b><a href="`+want+`">A channel</a>`) {
				t.Errorf("%s: no link to %s in %s", path, want, page)
			}
		}
	}
	search := "/search?" + url.Values{"in": {"youtube"}, "q": {"A channel"}}.Encode()
	if err := l.app.store.setChannels(t.Context(), map[string]string{videoURL("unheld"): "UCone"}); err != nil {
		t.Fatal(err)
	}
	link(search) // Its page would be missing, as nothing of the channel's is held or followed.
	if err := l.app.store.setFollows(t.Context(), "youtube", []follow{{"UCone", "A channel"}}, true); err != nil {
		t.Fatal(err)
	}
	link("/channel/UCone")
}

func TestOlderDatabaseKeepsItsVisits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "today.db")
	s, err := openStore(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{`DROP TABLE follows`, `DROP TABLE videos`, `INSERT INTO visits VALUES ('alpha', '` + time.Now().Format(time.DateOnly) + `', 4)`} {
		if err := s.exec(t.Context(), statement); err != nil {
			t.Fatal(err)
		}
	}
	s.db.Close()
	if s, err = openStore(path); err != nil {
		t.Fatal(err)
	}
	defer s.db.Close()
	if visited, err := s.visited(t.Context()); err != nil || visited["alpha"] != 4 {
		t.Errorf("got %v, %v", visited, err)
	}
}
