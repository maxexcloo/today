package web_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/integration"
)

// article is a page's card with a title.
func article(page, title string) string {
	for _, card := range strings.Split(page, "<article ")[1:] {
		if card, _, _ = strings.Cut(card, "</article>"); strings.Contains(card, title) {
			return card
		}
	}
	return ""
}

func TestProgressLooksTheSameEverywhere(t *testing.T) {
	l, _ := withEverything(t)
	l.Do(`INSERT INTO stremio_progress (item_id, position, length) VALUES (52, 1800, 7200)`)
	home := l.Page("/")
	for title, want := range map[string][]string{
		"A Tale":           {`<progress max="100" value="42"`, "Reading · 42%"},
		"An episode begun": {`<progress max="100" value="10"`, "9 Min Left"},
		"A film begun":     {`<progress max="100" value="25"`, "1 Hr 30 Min Left"},
	} {
		card := article(home, title)
		if !strings.Contains(card, "tile small") {
			t.Errorf("%s isn't small in %s", title, card)
		}
		for _, part := range want {
			if !strings.Contains(card, part) {
				t.Errorf("%s: no %s in %s", title, part, card)
			}
		}
	}
	if card := article(home, "An episode next"); strings.Contains(card, "<progress") || strings.Contains(card, "Left") || !strings.Contains(card, "10 Min") {
		t.Errorf("got %s", card)
	}
	if card := article(inView(l, "/books", "cards"), "A Tale"); !strings.Contains(card, "<progress ") {
		t.Errorf("got %s", card)
	}
	for path, title := range map[string]string{"/books": "A Tale", "/queue/in-progress": "An episode begun", "/tv/continue-watching": "A film begun"} {
		if card := article(inView(l, path, "thumbnails"), title); !strings.Contains(card, "<progress ") {
			t.Errorf("%s: got %s", path, card)
		}
	}
}

func TestContinueWatchingSaysWhereItGoesOn(t *testing.T) {
	l, c := apptest.WithStremio(t)
	c.Library[1] = apptest.StremioTitle("series", "tt200", "A Series", 3, integration.Object{"timeOffset": 600000, "duration": 1800000, "video_id": "tt200:1:4"})
	l.Shows(false)
	page := l.Page("/tv/continue-watching")
	for title, want := range map[string][]string{"A Series": {"S01E04", "20 Min Left", `<progress max="100" value="33"`}, "A Film": {">Film<", "1 Hr 39 Min Left", `<progress max="100" value="1"`}} {
		for _, part := range want {
			if card := article(page, title); !strings.Contains(card, part) || strings.Contains(card, "Watching") {
				t.Errorf("%s: no %s in %s", title, part, card)
			}
		}
	}
	// Some catalogues number a show's episodes without seasons.
	c.Library[1] = apptest.StremioTitle("series", "tt200", "A Series", 3, integration.Object{"timeOffset": 600000, "duration": 1800000, "video_id": "kitsu:12:34"})
	l.Shows(false)
	if card := article(l.Page("/tv/continue-watching"), "A Series"); !strings.Contains(card, "Episode 34") {
		t.Errorf("got %s", card)
	}
	// Once finished nothing is left of it.
	c.Library[1] = apptest.StremioTitle("series", "tt200", "A Series", 3)
	l.Shows(false)
	if n := l.Count(`SELECT COUNT(*) FROM stremio_progress WHERE position > 0`); n != 1 {
		t.Errorf("%d have progress", n)
	}
	if card := article(l.Page("/tv/shows"), "A Series"); card == "" || strings.Contains(card, "<progress") {
		t.Errorf("got %s", card)
	}
}

func TestFlairIsShown(t *testing.T) {
	l := apptest.New(t)
	l.Do(`INSERT INTO items (id, source, external_id, title, url, discussion_url, section, points, comments, picture, at) VALUES
		(1, 'reddit', 'a', 'A post', 'https://example.com/', 'https://reddit.example/r/one/comments/a/a/', 'one', 1, 0, '', ?)`, time.Now().Unix())
	l.Do(`INSERT INTO flairs (item_id, text) VALUES (1, 'News <1> · NSFW')`)
	for _, view := range []string{"cards", "list", "thumbnails"} {
		if card := article(inView(l, "/reddit", view), "A post"); !strings.Contains(card, `<span class="badge">News &lt;1&gt; · NSFW</span>`) {
			t.Errorf("%s: got %s", view, card)
		}
	}
}

func TestNewestMarksTheLastVisit(t *testing.T) {
	const line = "Before Your Last Visit"
	l := apptest.New(t)
	today := time.Now().Truncate(time.Second)
	for n := range 4 {
		l.Do(`INSERT INTO items (id, source, external_id, title, url, discussion_url, section, points, comments, picture, at) VALUES
			(?1, 'hn', ?1, 'Story ' || ?1, 'https://example.com/' || ?1, 'https://news.ycombinator.com/item?id=' || ?1, '', 200, 9, '', ?2)`, n+1, today.Add(-time.Duration(n)*time.Second).Unix())
	}
	if page := l.Page("/hn?sort=new"); strings.Contains(page, line) {
		t.Errorf("the first visit has it in %s", main(page))
	}
	visited := today.Add(-2 * time.Second).Unix() // Story 3's time.
	l.Do(`UPDATE settings SET value = ? WHERE name = 'hn-visit'`, fmt.Sprintf("%d %d", visited, today.Add(-10*time.Minute).Unix()))
	for range 2 { // It is one visit however often it is opened.
		_, after, found := strings.Cut(main(l.Page("/hn?sort=new")), line)
		if !found || strings.Contains(after, "Story 2") || !strings.Contains(after, "Story 3") {
			t.Errorf("got %s after it", after)
		}
	}
	for _, path := range []string{"/hn?sort=top", "/reddit", "/search?q=story"} {
		if strings.Contains(l.Page(path), line) {
			t.Errorf("%s has it", path)
		}
	}
	// After a while away it is where the reader last was, which nothing is newer than.
	l.Do(`UPDATE settings SET value = ? WHERE name = 'hn-visit'`, fmt.Sprintf("%d %d", visited, today.Add(-time.Hour).Unix()))
	l.Page("/hn")
	var value string
	if err := l.DB.QueryRow(`SELECT value FROM settings WHERE name = 'hn-visit'`).Scan(&value); err != nil || !strings.HasPrefix(value, fmt.Sprint(today.Add(-time.Hour).Unix())) {
		t.Errorf("got %q, %v", value, err)
	}
}
