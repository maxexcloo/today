package web_test

import (
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/store"
)

var (
	barGroup  = regexp.MustCompile(`(?s)<div class="choices (period|sort|filter)" role="group" aria-label="([^"]*)">(.*?)</div>`)
	barChoice = regexp.MustCompile(`<a href="([^"]*)"\s+(?:title="[^"]*"\s+)?(aria-current="(?:true|page)")?>(?:<span><svg.*?</svg>)?([^<]+)<`)
	barChosen = regexp.MustCompile(`popovertarget="bar"><span>Sort &amp; Filter</span> <small>([^<]*)</small>`)
	moreLink  = regexp.MustCompile(`<a class="more" href="([^"]*)">`)
)

// shownBar is what a page's bar offers, by group, with what is chosen as its button says.
func shownBar(page string) (groups []string, chosen string) {
	for _, group := range barGroup.FindAllStringSubmatch(page, -1) {
		var labels []string
		for _, choice := range barChoice.FindAllStringSubmatch(group[3], -1) {
			labels = append(labels, strings.TrimSpace(choice[3]))
		}
		groups = append(groups, group[1]+": "+strings.Join(labels, ", "))
	}
	if found := barChosen.FindStringSubmatch(page); found != nil {
		chosen = html.UnescapeString(found[1])
	}
	return groups, chosen
}

// everyPage follows More to the end, as without the script.
func everyPage(t *testing.T, l *apptest.Test, path string) (titles []string, pages int) {
	t.Helper()
	for path != "" {
		if pages++; pages > 20 {
			t.Fatalf("%s never ends", path)
		}
		page := l.Page(path)
		titles = append(titles, pageTitles(page)...)
		more := moreLink.FindStringSubmatch(page)
		if more == nil {
			break
		}
		if next := html.UnescapeString(more[1]); strings.HasPrefix(next, "?") {
			path, _, _ = strings.Cut(path, "?")
			path += next
		} else {
			path = next
		}
	}
	return titles, pages
}

// Every page has its choices in one order, and has them with nothing on it.
func TestEveryPageHasItsBar(t *testing.T) {
	l, _ := apptest.WithBooks(t)
	l.SetMiniflux("http://127.0.0.1:1")
	l.Sync(false)
	l.Do(`DELETE FROM items`)
	l.Do(`INSERT INTO follows (service, id, title) VALUES ('podcast', 'one', 'Show'), ('youtube', 'one', 'Channel')`)
	mine := "/lists/" + apptest.Itoa(l.ListOf("karakeep", "mine").ID)
	const progress = "filter: All, In Progress, Not Started"
	const lengths = "sort: Newest, Oldest, Shortest, Title"
	for path, want := range map[string][]string{
		"/hn":                  {"sort: Newest, Most Points", "filter: Top 10, Top 20, Top 50%, Homepage, All"},
		"/reddit":              {"period: Day, Week, Month, Year, All Time", "sort: Balanced, Most Points, Newest", "filter: All, Top 10, Top 20, Top 50%"},
		"/r/one":               {"period: Day, Week, Month, Year, All Time", "sort: Most Points, Newest", "filter: All, Top 10, Top 20, Top 50%"},
		"/feeds":               {"sort: Newest, Balanced"},
		"/youtube":             {"sort: Newest, Balanced, Shortest"},
		"/channel/one":         {"sort: Newest, Shortest"},
		"/podcasts":            {"sort: Newest, Balanced, Shortest", progress},
		"/podcasts/one":        {"sort: Newest, Shortest", progress},
		"/books":               {"sort: Newest, Oldest, Title", progress},
		"/books/1":             {"sort: Newest, Oldest, Title", progress},
		"/tv":                  nil,
		"/tv/upcoming":         nil,
		"/tv/shows":            {"sort: Last Watched, Title", "filter: All, Unwatched, Watched"},
		"/tv/films":            {"sort: Last Watched, Title", "filter: All, Unwatched, Watched"},
		"/queue":               {lengths},
		"/queue/youtube":       {lengths},
		"/queue/playlist":      {lengths},
		"/queue/podcast":       {lengths, progress},
		"/queue/in-progress":   {lengths},
		"/queue/unplayed":      {lengths},
		"/queue/book":          {"sort: Reading First, Newest, Oldest, Title", progress},
		"/queue/stremio":       {"sort: Newest, Oldest, Title", progress},
		"/playlist?list=mine":  {"sort: Playlist Order, Newest, Oldest, Shortest, Title"},
		mine:                   {"sort: Newest, Oldest, Title"},
		"/saved":               {"sort: Newest, Oldest, Title"},
		"/saved/karakeep":      {"sort: Newest, Oldest, Title"},
		"/saved/unsorted":      {"sort: Newest, Oldest, Title"},
		"/search?q=word":       {"sort: Best Match, Newest, Oldest", "filter: All, All of Hacker News"},
		"/search?q=a&in=saved": {"sort: Best Match, Newest, Oldest", "filter: All, Saved, All of Hacker News"},
	} {
		page := l.Page(path)
		checkMarkup(t, path, page)
		if got, _ := shownBar(page); !slices.Equal(got, want) {
			t.Errorf("%s: got %q, want %q", path, got, want)
		}
		if strings.Contains(page, "<article") || !strings.Contains(page, `class="card empty`) {
			t.Errorf("%s isn't empty", path)
		}
	}
	for path, want := range map[string]string{
		"/hn": "Newest", "/hn?sort=top&top=half": "Most Points · Top 50%", "/reddit?t=all&top=10": "All Time · Balanced · Top 10", "/podcasts?sort=short&progress=started": "Shortest · In Progress",
		"/podcasts?sort=title&progress=watched": "Newest", "/saved?sort=short": "Newest", "/search?q=a&sort=old&in=saved": "Oldest · Saved",
	} {
		if _, got := shownBar(l.Page(path)); got != want {
			t.Errorf("%s says %q is chosen, want %q", path, got, want)
		}
	}
}

// Shortest is of the whole source, with its pages in one order, whatever happens between them.
func TestShortestGoesThroughEverything(t *testing.T) {
	l := apptest.New(t)
	now := time.Now()
	const count = 230
	lengths := map[string]int{}
	var titles []string
	for n := range count {
		title := fmt.Sprintf("Video %03d", n)
		titles = append(titles, title)
		if err := l.Store.Save(t.Context(), store.Item{Source: "youtube", ExternalID: title, Title: title, Section: "One", URL: store.VideoURL(fmt.Sprint("v", n)), At: now.AddDate(0, 0, -n)}); err != nil {
			t.Fatal(err)
		}
		if n%10 != 0 { // One in ten isn't known, and many are the same.
			lengths[store.VideoURL(fmt.Sprint("v", n))] = 60 * (1 + n%7)
		}
		if n < 150 {
			l.Do(`INSERT INTO videos VALUES (?, ?)`, store.VideoURL(fmt.Sprint("v", n)), "UCone")
		}
	}
	if err := l.Store.SetVideoLengths(t.Context(), lengths); err != nil {
		t.Fatal(err)
	}
	length := func(title string) int {
		n := 0
		fmt.Sscanf(title, "Video %d", &n)
		if known := lengths[store.VideoURL(fmt.Sprint("v", n))]; known != 0 {
			return known
		}
		return 1 << 20
	}
	slices.SortStableFunc(titles, func(x, y string) int { return length(x) - length(y) })
	if got, pages := everyPage(t, l, "/youtube?sort=short"); pages != 3 || !slices.Equal(got, titles) {
		t.Errorf("got %d on %d pages: %q", len(got), pages, got)
	}
	own := slices.DeleteFunc(slices.Clone(titles), func(title string) bool { return title >= "Video 150" })
	if got, pages := everyPage(t, l, "/channel/UCone?sort=short"); pages != 2 || !slices.Equal(got, own) {
		t.Errorf("got %d on %d pages of the channel: %q", len(got), pages, got)
	}

	// Reading the first page and new videos coming in leave the next one going on from the same place.
	more := func(path string) string {
		found := moreLink.FindStringSubmatch(l.Page(path))
		if found == nil {
			t.Fatalf("%s has no more", path)
		}
		return "/youtube" + html.UnescapeString(found[1])
	}
	second := more("/youtube?sort=short&unread=1")
	for _, title := range titles[:100] {
		l.Do(`UPDATE items SET read = 1 WHERE title = ?`, title)
	}
	if err := l.Store.Save(t.Context(), store.Item{Source: "youtube", ExternalID: "new", Title: "New", URL: store.VideoURL("new"), At: now}); err != nil {
		t.Fatal(err)
	}
	if err := l.Store.SetVideoLengths(t.Context(), map[string]int{store.VideoURL("new"): 1}); err != nil {
		t.Fatal(err)
	}
	if got := pageTitles(l.Page(second)); !slices.Equal(got, titles[100:200]) {
		t.Errorf("got %q after reading the first", got)
	}
	if got := pageTitles(l.Page("/youtube?sort=short&unread=1")); got[0] != "New" || !slices.Equal(got[1:], titles[100:199]) {
		t.Errorf("got %q unread", got)
	}

	// A story is found on the page it is on.
	leads := func(from, want string) {
		t.Helper()
		response := httptest.NewRecorder()
		l.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, from, nil))
		if got := response.Header().Get("Location"); response.Code != http.StatusSeeOther || got != want {
			t.Errorf("%s: got %d to %s, want %s", from, response.Code, got, want)
		}
	}
	id := func(title string) string {
		return fmt.Sprint(l.Count(`SELECT id FROM items WHERE title = '` + title + `'`))
	}
	leads("/youtube?sort=short&at="+id(titles[98]), "/youtube?sort=short")
	leads("/youtube?after=5&sort=short&at="+id(titles[99]), "/youtube?after="+id(titles[98])+"&sort=short")
	leads("/youtube?sort=short&at=99999", "/youtube?sort=short")
	if got, _ := everyPage(t, l, "/youtube?sort=short&after=99999&day=2020-01-01"); len(got) != count+1 {
		t.Errorf("got %d after one that is gone", len(got))
	}
	l.Do(`UPDATE items SET read = 1`)
	if page := l.Page("/youtube?sort=short&unread=1"); !strings.Contains(page, "All Caught Up") {
		t.Errorf("got %s", page)
	}
}

func TestBalancedTakesEachOriginInTurn(t *testing.T) {
	l := apptest.New(t)
	l.SetMiniflux("http://127.0.0.1:1")
	noon := store.Midnight(time.Now())
	for _, source := range []string{"feed", "podcast", "youtube"} {
		for n, section := range []string{"Big", "Big", "Big", "Small", "Small"} {
			title := fmt.Sprint(section, " ", n)
			if err := l.Store.Save(t.Context(), store.Item{Source: source, ExternalID: title, Title: title, Section: section, URL: "https://example.com/" + source + fmt.Sprint(n), At: noon.Add(-time.Duration(n+1) * time.Minute)}); err != nil {
				t.Fatal(err)
			}
		}
	}
	for path, want := range map[string][]string{
		"/feeds": {"Big 0", "Big 1", "Big 2", "Small 3", "Small 4"}, "/feeds?sort=balanced": {"Big 0", "Small 3", "Big 1", "Small 4", "Big 2"},
		"/podcasts?sort=balanced": {"Big 0", "Small 3", "Big 1", "Small 4", "Big 2"}, "/youtube?sort=balanced": {"Big 0", "Small 3", "Big 1", "Small 4", "Big 2"},
	} {
		if got := pageTitles(l.Page(path)); !slices.Equal(got, want) {
			t.Errorf("%s: got %q, want %q", path, got, want)
		}
	}
}

// Episode 1 was begun, 2 and 5 weren't, 3 is played and 4 is archived. No length of 2 is known.
func TestEpisodesByProgressAndLength(t *testing.T) {
	l := apptest.New(t)
	at := time.Now()
	for n := range 5 {
		id := fmt.Sprint(n + 1)
		if err := l.Store.KeepEpisode(t.Context(), store.Episode{ID: id, Title: "Episode " + id, Show: "show", ShowTitle: "Show", At: at.AddDate(0, 0, -7*n), Length: int64([]int{900, 0, 300, 600, 60}[n]), Placed: true, Position: int64([]int{30, 0, 0, 0, 0}[n])}); err != nil {
			t.Fatal(err)
		}
	}
	item := func(id string) string { return `(SELECT id FROM items WHERE external_id = '` + id + `')` }
	l.Do(`UPDATE items SET watch = 'watched' WHERE external_id = '3'`)
	l.Do(`UPDATE items SET watch = 'later' WHERE external_id IN ('1', '2')`)
	l.Do(`INSERT INTO synced (item_id, kind, value, sent) VALUES (` + item("4") + `, 'archived', 1, 0)`)
	for path, want := range map[string][]string{
		"/podcasts":                                    {"Episode 1", "Episode 2", "Episode 3", "Episode 4", "Episode 5"},
		"/podcasts?progress=started":                   {"Episode 1"},
		"/podcasts?progress=unstarted":                 {"Episode 2", "Episode 5"}, // From the last day with one.
		"/podcasts/show?progress=unstarted":            {"Episode 2", "Episode 5"},
		"/podcasts?sort=short":                         {"Episode 5", "Episode 3", "Episode 4", "Episode 1", "Episode 2"},
		"/podcasts/show?sort=short&progress=unstarted": {"Episode 5", "Episode 2"},
		"/podcasts?sort=short&unread=1":                {"Episode 5", "Episode 4", "Episode 1", "Episode 2"},
		"/queue/podcast":                               {"Episode 1", "Episode 2"},
		"/queue/podcast?sort=old":                      {"Episode 2", "Episode 1"},
		"/queue/podcast?sort=short":                    {"Episode 1", "Episode 2"},
		"/queue/podcast?progress=started":              {"Episode 1"},
		"/queue/podcast?progress=unstarted":            {"Episode 2"},
	} {
		if got, _ := everyPage(t, l, path); !slices.Equal(got, want) {
			t.Errorf("%s: got %q, want %q", path, got, want)
		}
	}
	// Each choice keeps the others.
	page := html.UnescapeString(l.Page("/podcasts/show?sort=short&progress=unstarted&unread=1"))
	for _, want := range []string{"/podcasts/show?progress=unstarted&unread=1", "/podcasts/show?sort=short&unread=1", "/podcasts/show?progress=started&sort=short&unread=1", "/podcasts/show?progress=unstarted&sort=short"} {
		if !strings.Contains(page, `href="`+want+`"`) {
			t.Errorf("no link to %s", want)
		}
	}
	l.Do(`UPDATE episodes SET position = 0`)
	for path, all := range map[string]string{"/podcasts?progress=started": "/podcasts", "/podcasts?progress=started&sort=short": "/podcasts?sort=short", "/queue/podcast?progress=started&sort=old": "/queue/podcast?sort=old"} {
		if page := html.UnescapeString(l.Page(path)); !strings.Contains(page, "<h2>Nothing Matches</h2>") || !strings.Contains(page, `href="`+all+`">Show All</a>`) {
			t.Errorf("%s: got %s", path, page)
		}
	}
}

func TestBooksAreSortedAndFiltered(t *testing.T) {
	l, _ := apptest.WithBooks(t)
	for path, want := range map[string][]string{
		"/books":                                {"A Tale", "A Plan", "A Novelty"},
		"/books?sort=old":                       {"A Tale", "A Plan", "A Novelty"},
		"/books?sort=title":                     {"A Novelty", "A Plan", "A Tale"},
		"/books/1?sort=title":                   {"A Novelty", "A Tale"},
		"/books?progress=started":               {"A Tale"},
		"/books?progress=unstarted":             {"A Plan"},
		"/queue/book?progress=unstarted":        {"A Plan"},
		"/queue/book?progress=started&sort=old": {"A Tale"},
		"/books/2?progress=started":             nil,
	} {
		if got := pageTitles(l.Page(path)); !slices.Equal(got, want) {
			t.Errorf("%s: got %q, want %q", path, got, want)
		}
	}
	if page := l.Page("/books?sort=title"); strings.Contains(main(page), "<h2>") {
		t.Error("titles are on shelves")
	}
	if page := l.Page("/books/2?progress=started"); !strings.Contains(page, "Nothing Matches") {
		t.Errorf("got %s", page)
	}
	for status, want := range map[string][]string{"on_hold": {"A Tale"}, "": {"A Tale"}, "rereading": {"A Tale"}, "finished": nil, "abandoned": nil} {
		l.Do(`UPDATE books SET status = ? WHERE item_id = (SELECT id FROM items WHERE external_id = '11' AND source = 'book')`, status)
		if got := pageTitles(l.Page("/books?progress=started")); !slices.Equal(got, want) {
			t.Errorf("%s: got %q in progress", status, got)
		}
	}
}

func TestStremioLibraryIsSortedAndFiltered(t *testing.T) {
	l, _ := withGroups(t)
	for path, want := range map[string][]string{
		"/tv/shows":                         {"A Show", "Midway", "A Series"},
		"/tv/shows?sort=title":              {"A Series", "A Show", "Midway"},
		"/tv/films?sort=title":              {"A Coming Film", "A Film", "An Old Film"},
		"/tv/films?progress=watched":        {"An Old Film"},
		"/tv/films?progress=unwatched":      {"A Film", "A Coming Film"},
		"/tv/new-episodes?progress=watched": {"S01E02 · Second", "S01E01 · Pilot", "S01E01 · Last Week"}, // Which has no filter.
		"/queue/stremio?progress=started":   {"A Film", "Midway"},
		"/queue/stremio?progress=unstarted": {"A Coming Film", "A Series"},
	} {
		got := pageTitles(l.Page(path))
		if strings.HasPrefix(path, "/queue") {
			slices.Sort(got)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: got %q, want %q", path, got, want)
		}
	}
}

// Queue and playlists are held whole, so their pages are of one order.
func TestPlaylistsAreSortedByLength(t *testing.T) {
	l := apptest.WithLists(t)
	l.Sync(false)
	const count = 130
	lengths := map[string]int{}
	var entries []store.Entry
	for n := range count {
		url := store.VideoURL(fmt.Sprintf("e%03d", n))
		entries = append(entries, store.Entry{Key: fmt.Sprint(n), URL: url, Title: fmt.Sprintf("Entry %03d", n), At: time.Unix(int64(1000+n), 0)})
		if n != 5 {
			lengths[url] = count - n
		}
	}
	if err := l.Store.Fill(t.Context(), l.ListOf("youtube", "mine").ID, count, entries); err != nil {
		t.Fatal(err)
	}
	if err := l.Store.SetVideoLengths(t.Context(), lengths); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/playlist?list=mine&sort=short", "/queue/youtube?sort=short", "/queue?sort=short"} {
		var got []string
		first := l.Page(path)
		got = pageTitles(first)
		more := moreLink.FindStringSubmatch(first)
		if more == nil {
			t.Fatalf("%s has one page", path)
		}
		base, _, _ := strings.Cut(path, "?")
		got = append(got, pageTitles(l.Page(base+html.UnescapeString(more[1])))...)
		if len(got) != count || got[0] != "Entry 129" || got[count-2] != "Entry 000" || got[count-1] != "Entry 005" || !slices.IsSortedFunc(got[:count-1], func(x, y string) int { return strings.Compare(y, x) }) {
			t.Errorf("%s: got %d: %q", path, len(got), got)
		}
	}
	if got := pageTitles(l.Page("/playlist?list=mine")); got[0] != "Entry 000" {
		t.Errorf("got %q in its own order", got[0])
	}
}

func TestSearchIsSortedAndHidesRead(t *testing.T) {
	l := apptest.WithLists(t)
	l.Sync(false)
	now := time.Now()
	for n, title := range []string{"Harbour", "The harbour", "Harbours"} {
		if err := l.Store.Save(t.Context(), store.Item{Source: []string{"hn", "hn", "youtube"}[n], ExternalID: title, Title: title, URL: "https://example.com/" + title, At: now.AddDate(0, 0, []int{-2, -3, -1}[n])}); err != nil {
			t.Fatal(err)
		}
	}
	l.Do(`UPDATE items SET read = 1 WHERE title = 'Harbour'`)
	for path, want := range map[string][]string{
		"/search?q=harbour":                      {"Harbour", "The harbour", "Harbours"},
		"/search?q=harbour&sort=new":             {"Harbours", "Harbour", "The harbour"},
		"/search?q=harbour&sort=old":             {"The harbour", "Harbour", "Harbours"},
		"/search?q=harbour&sort=old&in=hn":       {"The harbour", "Harbour"},
		"/search?q=harbour&sort=new&unread=1":    {"Harbours", "The harbour"},
		"/search?q=harbour&sort=other&in=hn":     {"Harbour", "The harbour"},
		"/search?q=harbour&unread=1&in=youtube":  {"Harbours"},
		"/search?q=nothing+here&sort=old&in=all": nil,
	} {
		if got := pageTitles(l.Page(path)); !slices.Equal(got, want) {
			t.Errorf("%s: got %q, want %q", path, got, want)
		}
	}
	page := html.UnescapeString(l.Page("/search?q=harbour&sort=old&unread=1&in=hn"))
	for _, want := range []string{`href="/search?in=hn&q=harbour&unread=1"`, `href="/search?q=harbour&sort=old&unread=1"`, `href="/search?in=hn-all&q=harbour"`, `name="sort" value="old"`, `name="unread" value="1"`, `href="/youtube?unread=1"`} {
		if !strings.Contains(page, want) {
			t.Errorf("no %s", want)
		}
	}
	l.Do(`UPDATE items SET read = 1`)
	if page := l.Page("/search?q=harbour&unread=1"); !strings.Contains(page, "All Caught Up") || !strings.Contains(page, `href="/search?q=harbour">Show Read</a>`) {
		t.Errorf("got %s", page)
	}
}
