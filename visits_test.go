package main

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"testing"
	"time"
)

var sidebarSub = regexp.MustCompile(`<a [^>]*href="/r/(\w+)"`)

func testVisits(t *testing.T) (l listsTest, open func(path, from string) string) {
	l, _ = testAddresses(t)
	if err := l.app.store.setSetting(t.Context(), "subreddits", "delta Beta alpha Example"); err != nil {
		t.Fatal(err)
	}
	handler := l.app.handler()
	return l, func(path, from string) string {
		request := httptest.NewRequest(http.MethodGet, path, nil)
		request.Header.Set("Referer", from)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusOK {
			t.Errorf("%s: got %d", path, response.Code)
		}
		return response.Body.String()
	}
}

func TestVisitsAreCountedOnce(t *testing.T) {
	l, open := testVisits(t)
	const here = "http://example.com"
	for _, test := range []struct {
		path, from string
		want       int
	}{
		{"/r/beta", "", 1},
		{"/r/beta/", here + "/", 1},
		{"/r/BETA/top?t=week&unread=1", here + "/reddit?t=week&unread=1", 1},
		{"/r/beta", here + "/r/alpha", 1},
		{"/r/beta", here + "/r/beta/comments/abc1/a_post/", 1},
		{"/r/beta", "https://reddit.example/r/beta", 1},
		{"/r/beta/new", here + "/r/beta", 0},
		{"/r/beta", here + "/r/Beta/new/", 0},
		{"/r/beta?unread=1", here + "/r/beta/top?t=week", 0},
		{"/r/beta?day=2026-01-31", here + "/r/beta", 0},
		{"/r/beta?from=100", "", 0},
		{"/r/other", "", 0},
		{"/reddit", "", 0},
	} {
		l.do(`DELETE FROM visits`)
		open(test.path, test.from)
		if got := l.count(`SELECT IFNULL(SUM(count), 0) FROM visits`); got != test.want {
			t.Errorf("%s from %q: got %d, want %d", test.path, test.from, got, test.want)
		}
	}
}

func TestSidebarIsSortedByVisits(t *testing.T) {
	l, open := testVisits(t)
	expect := func(page string, want ...string) {
		t.Helper()
		var got []string
		for _, link := range sidebarSub.FindAllStringSubmatch(page, -1) {
			if !slices.Contains(got, link[1]) {
				got = append(got, link[1])
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	day := func(ago int) string { return time.Now().AddDate(0, 0, -ago).Format(time.DateOnly) }

	expect(open("/", ""), "alpha", "Beta", "delta", "Example")
	open("/r/DELTA", "")
	expect(open("/r/delta", ""), "delta", "alpha", "Beta", "Example")

	// Opened posts count, but not ones skipped over or older than 90 days.
	for n, p := range []struct {
		sub     string
		ago     int
		skipped bool
	}{{"beta", 1, false}, {"BETA", 2, false}, {"Beta", 90, false}, {"alpha", 91, false}, {"alpha", 92, false}, {"alpha", 1, true}, {"alpha", 2, true}, {"alpha", 3, true}, {"alpha", 4, true}} {
		id := int64(100 + n)
		l.do(`INSERT INTO items (id, source, external_id, title, url, discussion_url, section, points, comments, picture, at, read)
			VALUES (?1, 'reddit', ?1, 'A post', '', '', ?2, 0, 0, '', ?3, 1)`, id, p.sub, time.Now().AddDate(0, 0, -p.ago).Unix())
		if p.skipped {
			l.do(`INSERT INTO skipped VALUES (?, 0)`, id)
		}
	}
	expect(open("/", ""), "Beta", "delta", "alpha", "Example")

	// Old visits don't count, and go with the next one.
	l.do(`INSERT INTO visits VALUES ('example', ?, 50), ('alpha', ?, 7)`, day(91), day(90))
	expect(open("/", ""), "alpha", "Beta", "delta", "Example")
	open("/r/example", "")
	expect(open("/", ""), "alpha", "Beta", "delta", "Example")
	if got := l.count(`SELECT COUNT(*) FROM visits WHERE count >= 7`); got != 1 {
		t.Errorf("kept %d old days, want 1", got)
	}
}

func TestVisitThatIsNotRecordedStillShowsThePage(t *testing.T) {
	l, open := testVisits(t)
	l.do(`CREATE TRIGGER refuse BEFORE INSERT ON visits BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	open("/r/beta", "")
	if got := l.count(`SELECT COUNT(*) FROM visits`); got != 0 {
		t.Errorf("recorded %d visits", got)
	}
}
