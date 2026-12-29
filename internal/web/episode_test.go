package web_test

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/integration"
)

var episodeRow = regexp.MustCompile(`(?s)<article [^>]*class="episode .*?</article>`)

// inList is a page with every group's view set to a list.
func inList(l *apptest.Test, path string) string {
	request := httptest.NewRequest(http.MethodGet, path, nil)
	for _, group := range []string{"podcast", "youtube"} {
		request.AddCookie(&http.Cookie{Name: "view-" + group, Value: "list"})
	}
	response := httptest.NewRecorder()
	l.Handler().ServeHTTP(response, request)
	return response.Body.String()
}

func TestEpisodesHaveAListOfTheirOwn(t *testing.T) {
	l := apptest.WithPodcasts(t)
	l.Casts.Playlists = []integration.Object{{"uuid": apptest.UUID(200), "title": "Mine", "manual": true, "episodes": []integration.Object{{"episode": apptest.UUID(1), "podcast": apptest.UUID(100), "title": "Episode 1"}}, "episodeOrder": []string{apptest.UUID(1)}}}
	l.Casts.UpNext = []string{apptest.UUID(1)}
	l.Again(false)
	for path, want := range map[string]int{"/podcasts": 2, "/podcasts/" + apptest.UUID(100): 2, "/queue/podcast": 1, "/queue/up-next": 1, l.List("Mine").Address(): 1} {
		page := inList(l.Test, path)
		checkMarkup(t, path, page)
		rows := episodeRow.FindAllString(page, -1)
		if len(rows) != want || strings.Count(page, "<article") != want {
			t.Fatalf("%s: got %s", path, page)
		}
		if !strings.Contains(page, `<body class="episodes `) || !strings.Contains(page, ` red">`) || strings.Contains(page, `class="number"`) || strings.Contains(page, `class="line `) {
			t.Errorf("%s looks like Hacker News: %s", path, page)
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

	// Thumbnails are still the usual, and a list with videos too is as it was.
	if page := l.Page("/podcasts"); !strings.Contains(page, `<body class="thumbnails `) || episodeRow.MatchString(page) {
		t.Errorf("got %s", page)
	}
	for _, path := range []string{"/youtube", "/queue"} {
		if page := inList(l.Test, path); !strings.Contains(page, `<body class="list `) || !strings.Contains(page, `class="line `) || episodeRow.MatchString(page) {
			t.Errorf("%s: got %s", path, page)
		}
	}
}
