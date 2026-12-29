package web_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/integration"
)

var episodeRow = regexp.MustCompile(`(?s)<article [^>]*class="episode .*?</article>`)

// inList is a page with every group's view set to a list.
func inList(l *apptest.Test, path string) string { return inView(l, path, "list") }

// inView is a page with every group's view chosen.
func inView(l *apptest.Test, path, view string) string {
	request := httptest.NewRequest(http.MethodGet, path, nil)
	for _, group := range []string{"book", "hn", "podcast", "queue", "saved", "youtube"} {
		request.AddCookie(&http.Cookie{Name: "view-" + group, Value: view})
	}
	response := httptest.NewRecorder()
	l.Handler().ServeHTTP(response, request)
	return response.Body.String()
}

func TestEpisodesHaveAListOfTheirOwn(t *testing.T) {
	l := apptest.WithPodcasts(t)
	l.Casts.Playlists = []integration.Object{{"uuid": apptest.UUID(200), "title": "Mine", "manual": true, "episodes": []integration.Object{{"episode": apptest.UUID(1), "podcast": apptest.UUID(100), "title": "Episode 1"}}, "episodeOrder": []string{apptest.UUID(1)}}}
	l.Casts.UpNext = []string{apptest.UUID(1)}
	l.Casts.Started = []string{apptest.UUID(2)}
	l.Casts.Set(2, "playingStatus", 2)
	l.Again(false)
	l.App.PocketCasts.Note(time.Hour, nil)
	for path, want := range map[string]int{"/podcasts": 2, "/podcasts/" + apptest.UUID(100): 2, "/queue/podcast": 2, "/queue/in-progress": 1, "/queue/unplayed": 2, l.List("Mine").Address(): 1} {
		page := inList(l.Test, path)
		checkMarkup(t, path, page)
		rows := episodeRow.FindAllString(page, -1)
		if len(rows) != want || strings.Count(page, "<article") != want {
			t.Fatalf("%s: got %s", path, page)
		}
		if !strings.Contains(page, `<body class="episodes `) || !strings.Contains(page, ` red">`) || strings.Contains(page, `class="number"`) || strings.Contains(page, `class="line `) {
			t.Errorf("%s looks like Hacker News: %s", path, page)
		}
		if got := footer(t, page); got != "Pocket Casts" {
			t.Errorf("%s has %q in its footer", path, got)
		}
		for _, name := range []string{"Cards", "List", "Thumbnails"} {
			if !strings.Contains(page, "</svg>"+name+"</a>") {
				t.Errorf("%s doesn't offer %s", path, name)
			}
		}
		for _, row := range rows {
			shown, menu, _ := strings.Cut(row, `class="menu options"`)
			for _, want := range []string{`src="https://static.pocketcasts.com/discover/images/webp/480/` + apptest.UUID(100) + `.webp"`, "#icon-podcast", `<a class="title" href="https://pca.st/episode/`,
				">A Show</a>", "1 Hr 2 Min", "<time ", `<a class="play" href="https://pca.st/episode/`, `data-on="later"`, `/save"`, `class="dots"`} {
				if !strings.Contains(shown, want) {
					t.Errorf("%s has no %s in %s", path, want, shown)
				}
			}
			if strings.Contains(shown, `class="votes"`) {
				t.Errorf("%s has votes outside its menu: %s", path, shown)
			}
			for _, want := range []string{">Play<", "Queue<", ">Played<", ">Like<", ">Dislike<", ">Star<"} {
				if !strings.Contains(menu, want) || !strings.Contains(menu, "#icon-thumb-up") {
					t.Errorf("%s has no %s in %s", path, want, menu)
				}
			}
		}
	}

	// It is the usual on every page of only episodes, thumbnails can be chosen, and a list with videos too is as it was.
	for page, want := range map[string]string{l.Page("/podcasts"): "episodes", l.Page("/queue/podcast"): "episodes", l.Page("/queue/in-progress"): "episodes", l.Page("/queue/unplayed"): "episodes", l.Page(l.List("Mine").Address()): "episodes",
		inView(l.Test, "/podcasts", "thumbnails"): "thumbnails", inView(l.Test, "/queue/podcast", "thumbnails"): "thumbnails"} {
		if !strings.Contains(page, `<body class="`+want+` `) || episodeRow.MatchString(page) != (want == "episodes") {
			t.Errorf("want %s, got %s", want, page)
		}
	}
	for _, path := range []string{"/youtube", "/queue"} {
		if page := inList(l.Test, path); !strings.Contains(page, `<body class="list `) || !strings.Contains(page, `class="line `) || episodeRow.MatchString(page) {
			t.Errorf("%s: got %s", path, page)
		}
	}
}

func TestInProgressAndUnplayedPages(t *testing.T) {
	l := apptest.WithPodcasts(t)
	l.Casts.Fresh = nil
	l.Again(false)
	for path, want := range map[string][2]string{"/queue/in-progress": {"In Progress", "Nothing in Progress"}, "/queue/unplayed": {"Unplayed", "Nothing Unplayed"}} {
		page := l.Page(path)
		checkMarkup(t, path, page)
		if !strings.Contains(page, "<h1>"+want[0]+"</h1>") || !strings.Contains(page, "<h2>"+want[1]+"</h2>") {
			t.Errorf("%s: got %s", path, page)
		}
	}
	l.Casts.Fresh = []string{apptest.UUID(1), apptest.UUID(2)}
	l.Casts.Set(1, "playedUpTo", 60)
	l.Again(false)
	for path, want := range map[string][]string{"/queue/in-progress": {"Episode 1"}, "/queue/unplayed": {"Episode 1", "Episode 2"}, "/queue/unplayed?sort=old": {"Episode 2", "Episode 1"}} {
		page := l.Page(path)
		checkMarkup(t, path, page)
		if got := pageTitles(page); !slices.Equal(got, want) {
			t.Errorf("%s: got %q, want %q", path, got, want)
		}
		if strings.Count(page, "<h1>") != 1 || strings.Contains(main(page), "<h2>") || !strings.Contains(page, ">Oldest</a>") {
			t.Errorf("%s: got %s", path, page)
		}
	}
}

// A played episode counts as read wherever that matters, without being stored as read.
func TestPlayedEpisodesCountAsRead(t *testing.T) {
	l := apptest.WithPodcasts(t)
	l.Again(false)
	show := "/podcasts/" + apptest.UUID(100)
	unread := func(want string) {
		t.Helper()
		if got := l.Page("/podcasts"); !strings.Contains(apptest.Sidebar.FindString(got), "Pocket Casts</span> <small"+want) {
			t.Errorf("the sidebar doesn't have %s", want)
		}
		var answer struct {
			Counts struct {
				Unread struct {
					BySource map[string]int `json:"by_source"`
				}
			}
			Top []struct{ Title string }
		}
		if err := json.Unmarshal([]byte(l.Page("/api/briefing")), &answer); err != nil {
			t.Fatal(err)
		}
		top := 0
		for _, each := range answer.Top {
			if strings.HasPrefix(each.Title, "Episode") {
				top++
			}
		}
		if n := answer.Counts.Unread.BySource["podcast"]; !strings.HasSuffix(want, fmt.Sprint(">", n)) || top != n {
			t.Errorf("%d are unread and %d are at the top, want %s", n, top, want)
		}
	}
	unread(">2")
	l.Watch("3", "watched")
	unread(">1")
	if got := pageTitles(l.Page(show + "?unread=1")); !slices.Equal(got, []string{"Episode 2"}) {
		t.Errorf("Hide Read shows %q", got)
	}
	for _, view := range []string{"cards", "list", "thumbnails"} {
		if page := inView(l.Test, "/podcasts", view); strings.Count(page, ` read" data-played>`) != 1 || strings.Count(page, ` read"`) != 1 {
			t.Errorf("as %s it doesn't look read: %s", view, page)
		}
	}
	if l.Item(3).Read || l.Opened(3) {
		t.Error("it was stored as read")
	}
	l.Watch("4", "watched")
	unread(` class="zero">0`)
	l.Watch("3", "")
	unread(">1")
}
