package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/config"
	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/integrations/karakeep"
	"github.com/maxexcloo/today/internal/integrations/reddit"
	"github.com/maxexcloo/today/internal/store"
)

func ids(items []store.Item) (ids []int64) {
	for _, i := range items {
		ids = append(ids, i.ID)
	}
	return ids
}

func TestChooseTakesTheTopOfASource(t *testing.T) {
	var items []store.Item
	for n := range 30 {
		items = append(items, store.Item{ID: int64(30 - n), Points: 1 + (n*7)%30, Read: n == 0, At: time.Unix(int64(30-n), 0)})
	}
	items = append(items, store.Item{ID: 31}) // Its points are hidden.
	got, _ := view{Source: "hn", Top: "10"}.choose(items)
	if len(got) != 10 || !slices.IsSortedFunc(got, func(x, y store.Item) int { return y.At.Compare(x.At) }) ||
		slices.ContainsFunc(got, func(i store.Item) bool { return i.Points < 21 }) {
		t.Errorf("got %+v", got)
	}
	if got, _ := (view{Source: "hn", Sort: "top"}).choose(items); len(got) != 31 || got[0].Points != 30 {
		t.Errorf("got %d items, first %+v", len(got), got[0])
	}
	if got := (view{Source: "hn", Unread: true}).hide(items); len(got) != 30 || len(items) != 31 {
		t.Errorf("got %d unread items", len(got))
	}
	items[3].Homepage, items[30].Homepage = true, true
	if got, _ := (view{Source: "hn", Top: "homepage"}).choose(items); !slices.Equal(ids(got), []int64{27, 31}) {
		t.Errorf("got %v on the homepage", ids(got))
	}
	if got, _ := (view{Source: "youtube", Top: "10"}).choose(items); len(got) != 31 {
		t.Errorf("got %d videos", len(got))
	}
}

func TestBalancedTakesEverySubredditInTurn(t *testing.T) {
	items := []store.Item{
		{ID: 1, Section: "big", Points: 900}, {ID: 2, Section: "big", Points: 800}, {ID: 3, Section: "big", Points: 700},
		{ID: 4, Section: "small", Points: 5}, {ID: 5, Section: "small", Points: 9}, {ID: 6, Section: "middle", Points: 60},
	}
	order := func(v view) []int64 {
		v.Source = "reddit"
		likely, _ := v.choose(items)
		return ids(likely)
	}
	if got := order(view{}); !slices.Equal(got, []int64{1, 6, 5, 2, 4, 3}) {
		t.Errorf("got %v", got)
	}
	if got := order(view{Top: "half"}); !slices.Equal(got, []int64{1, 6, 5}) {
		t.Errorf("got %v as the top half", got)
	}
	if got := order(view{Sort: "top"}); !slices.Equal(got, []int64{1, 2, 3, 6, 5, 4}) {
		t.Errorf("got %v by points", got)
	}
}

func TestPageKeepsHeadingsAcrossPages(t *testing.T) {
	groups := []group{
		{day: "Monday", Cards: cards(make([]store.Item, 90), 1)}, {day: "Monday", Unlikely: true, Cards: cards(make([]store.Item, 20), 91)},
		{day: "Sunday", Cards: cards(make([]store.Item, 5), 1)},
	}
	first, further := page(groups, 0)
	if !further || len(first) != 2 || first[0].Heading != "Monday" || first[1].Heading != "" || len(first[1].Cards) != 10 {
		t.Errorf("got %d groups, further %v", len(first), further)
	}
	second, further := page(groups, pageSize)
	if further || len(second) != 2 || second[0].Heading != "Monday" || second[0].Cards[0].Number != 101 || second[1].Heading != "Sunday" {
		t.Errorf("got %d groups, further %v", len(second), further)
	}
}

// Balanced goes by every post, so reading some moves none past the start of the next page.
func TestReadingLeavesBalancedOrder(t *testing.T) {
	var items []store.Item
	for n := range 12 {
		items = append(items, store.Item{ID: int64(n + 1), Section: []string{"one", "two", "two"}[n%3], Points: 100 - n})
	}
	v := view{Source: "reddit", Unread: true}
	before, _ := v.choose(items)
	items[0].Read, items[3].Read = true, true
	after, _ := v.choose(items)
	after = v.hide(after)
	want := slices.DeleteFunc(before, func(i store.Item) bool { return i.ID == 1 || i.ID == 4 })
	if !slices.EqualFunc(after, want, func(x, y store.Item) bool { return x.ID == y.ID }) {
		t.Errorf("got %v, want %v", after, want)
	}
}

func TestForYouSortsByScoreInBands(t *testing.T) {
	at := func(n int64) time.Time { return time.Unix(n, 0) }
	// Given newest first. Item 5 isn't scored, so it has 50.
	items := []store.Item{
		{ID: 9, Section: "a", Points: 1, Score: 12, At: at(9)}, {ID: 8, Section: "a", Points: 2, Score: 71, At: at(8)},
		{ID: 7, Section: "a", Points: 3, Score: 100, At: at(7)}, {ID: 6, Section: "b", Points: 90, Score: 49, At: at(6)},
		{ID: 5, Section: "a", Points: 80, Score: 50, At: at(5)}, {ID: 4, Section: "a", Points: 70, Score: 59, At: at(4)},
		{ID: 3, Section: "b", Points: 5, Score: 58, At: at(3)}, {ID: 2, Section: "b", Points: 6, Score: 29, At: at(2)},
		{ID: 1, Section: "a", Points: 7, Score: 90, At: at(1)},
	}
	for _, test := range []struct {
		view             view
		likely, unlikely []int64
	}{
		{view{Source: "hn", Ranked: true}, []int64{7, 1, 8, 5, 4, 3, 6}, []int64{2, 9}},
		{view{Source: "youtube", Ranked: true}, []int64{7, 1, 8, 5, 4, 3, 6}, []int64{2, 9}},
		{view{Source: "feed", Ranked: true, Sort: "new"}, []int64{8, 7, 6, 5, 4, 3, 1}, []int64{9, 2}},
		// Balanced gives 6, 5, 4, 3, 1, 7 and 8, which each band keeps.
		{view{Source: "reddit", Ranked: true}, []int64{1, 7, 8, 5, 4, 3, 6}, []int64{2, 9}},
		{view{Source: "reddit", Ranked: true, Period: "week"}, []int64{1, 7, 8, 5, 4, 3, 6}, []int64{2, 9}},
		{view{Source: "reddit", Ranked: true, Sub: "a"}, []int64{1, 7, 8, 5, 4, 3, 6}, []int64{2, 9}},
		{view{Source: "reddit", Ranked: true, Sort: "balanced"}, []int64{6, 5, 4, 3, 1, 7, 8}, []int64{2, 9}},
		// Too few of a longer period are scored, so it keeps Balanced.
		{view{Source: "reddit", Ranked: true, Period: "month"}, []int64{6, 5, 4, 3, 1, 7, 8}, []int64{2, 9}},
		// The top is chosen by points, or by Balanced on Reddit, then sorted.
		{view{Source: "hn", Ranked: true, Top: "half"}, []int64{1, 5, 4, 6}, []int64{2}},
		{view{Source: "reddit", Ranked: true, Top: "half"}, []int64{1, 5, 4, 6}, []int64{2}},
		// Without a model, scores left from one do nothing.
		{view{Source: "hn"}, []int64{9, 8, 7, 6, 5, 4, 3, 2, 1}, nil},
		{view{Source: "youtube"}, []int64{9, 8, 7, 6, 5, 4, 3, 2, 1}, nil},
		{view{Source: "reddit"}, []int64{6, 5, 4, 2, 1, 3, 7, 8, 9}, nil},
		{view{Source: "reddit", Sub: "a"}, []int64{6, 5, 4, 1, 2, 3, 7, 8, 9}, nil},
	} {
		likely, unlikely := test.view.choose(items)
		if !slices.Equal(ids(likely), test.likely) || !slices.Equal(ids(unlikely), test.unlikely) {
			t.Errorf("%+v: got %v and %v", test.view, ids(likely), ids(unlikely))
		}
	}
}

func TestViewsLinkToShortAddresses(t *testing.T) {
	playlist := &store.List{ID: 7, Service: "youtube", Remote: "PL_1"}
	for _, test := range []struct{ got, want string }{
		{view{Source: "hn", Sort: "top", Top: "10"}.With("unread", "1"), "/hn?sort=top&top=10&unread=1"},
		{view{Source: "hn"}.With("top", "homepage"), "/hn?top=homepage"},
		{view{Source: "hn", Top: "homepage"}.With("top", ""), "/hn"},
		{view{Source: "hn", Top: "homepage"}.With("day", "2026-01-31"), "/front?day=2026-01-31&top=homepage"},
		{view{Source: "hn", Top: "homepage"}.With("source", "reddit"), "/reddit"},
		{view{Source: "hn", Top: "half"}.With("source", "reddit"), "/reddit?top=half"},
		{view{Source: "hn", Top: "other"}.With("sort", "top"), "/hn?sort=top"},
		{view{Source: "hn"}.With("day", "2026-01-31"), "/front?day=2026-01-31"},
		{view{Source: "hn", Day: "2026-01-31", Top: "10"}.With("source", "youtube"), "/youtube?day=2026-01-31"},
		{view{Source: "reddit", Sort: "top"}.With("period", "week"), "/reddit?sort=top&t=week"},
		{view{Source: "reddit", Sort: "top", Period: "week"}.With("reddit", "one"), "/r/one/top?t=week"},
		{view{Source: "reddit", Sub: "one"}.With("sort", "new"), "/r/one/new"},
		{view{Source: "reddit", Sub: "one", Sort: "new", Period: "week"}.With("sort", ""), "/r/one/top?t=week"},
		{view{Source: "reddit", Sub: "one", Sort: "new", Period: "week"}.With("source", "hn"), "/hn"},
		{view{Source: "list", List: playlist}.With("source", "reddit"), "/reddit"},
		{view{List: playlist, Sort: "old"}.address(), "/playlist?list=PL_1&sort=old"},
		{view{List: playlist, Sort: "new"}.address(), "/playlist?list=PL_1&sort=new"},
		{view{Source: "queue", Sort: "new"}.address(), "/queue"},
		{view{Source: "own", Sort: "new"}.address(), "/queue/playlist"},
		{view{Source: "queue", Queued: "youtube", Sort: "old"}.address(), "/queue/youtube?sort=old"},
		{view{List: &store.List{ID: 7, Service: "youtube"}}.address(), "/lists/7"},
		{view{List: &store.List{ID: 9, Service: "podcast", Remote: "one"}, Sort: "new"}.address(), "/lists/9?sort=new"},
		{view{Source: "book", Sub: "1"}.address(), "/books/1"},
		{view{Source: "book"}.With("book", "2"), "/books/2"},
		{view{Source: "book", Sub: "1", Unread: true}.With("source", "book"), "/books?unread=1"},
		{view{Source: "book", Sub: "1"}.With("unread", "1"), "/books/1?unread=1"},
		{view{Source: "podcast"}.With("day", "2026-01-31"), "/podcasts?day=2026-01-31"},
		{view{Source: "inprogress", Sort: "old"}.address(), "/queue/in-progress?sort=old"},
		{view{Source: "unplayed"}.address(), "/queue/unplayed"},
		{view{List: &store.List{ID: 8, Service: "karakeep"}, Sort: "old"}.address(), "/lists/8?sort=old"},
	} {
		if test.got != test.want {
			t.Errorf("got %s, want %s", test.got, test.want)
		}
	}
}

func TestSavedLinksHaveTheirSitesIcons(t *testing.T) {
	for link, want := range map[string]string{
		"https://news.ycombinator.com/item?id=70":           "hn",
		"https://news.ycombinator.com/newest":               "link",
		"https://old.reddit.com/r/Example/comments/abc1/a/": "reddit",
		"https://redd.it/abc1":                              "reddit",
		"https://notreddit.com/r/Example":                   "link",
		"https://youtu.be/video":                            "youtube",
		"https://www.youtube.com/watch?v=video":             "youtube",
		"https://example.com/page":                          "link",
	} {
		for _, i := range []store.Item{{Source: "link", ID: 1, URL: link}, {Source: "feed", URL: link}} {
			if got := (story{i}).Kind(); got != want {
				t.Errorf("%+v: got %q", i, got)
			}
		}
		if got := (story{store.Item{Source: "feed", ID: 1, URL: link}}).Kind(); got != "feed" {
			t.Errorf("a feed's entry got %q", got)
		}
	}
}

// open is the server with a store and integrations, none of which are started.
func open(t *testing.T, integrations func(st *store.Store) []integration.Integration) *server {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "today.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	s := &server{registry: &integration.Registry{}, store: st}
	s.registry.Add(integrations(st)...)
	return s
}

func TestListLabelsAndOrder(t *testing.T) {
	s := open(t, func(st *store.Store) []integration.Integration {
		return []integration.Integration{karakeep.New(config.Service{Key: "key", URL: "http://127.0.0.1:1"}, config.Service{}, http.DefaultClient, st, nil)}
	})
	for n, made := range []struct {
		parents, title string
		filled         bool
	}{{"", "Reading", true}, {"Imported / ", "Reading", true}, {"Imported / Bar / ", "Old", true}, {"A / Same / ", "Twin", true}, {"B / Same / ", "Twin", true}, {"", "Empty", false}} {
		if _, err := s.store.TakeList(t.Context(), "karakeep", 0, store.List{Remote: fmt.Sprint("made", n), Parents: made.parents, Title: made.title, Editable: true, Owned: true}); err != nil {
			t.Fatal(err)
		}
		if made.filled {
			lists, err := s.store.Lists(t.Context(), "karakeep")
			if err != nil {
				t.Fatal(err)
			}
			at := slices.IndexFunc(lists, func(l store.List) bool { return l.Remote == fmt.Sprint("made", n) })
			if err := s.store.Fill(t.Context(), lists[at].ID, -1, []store.Entry{{Key: "one", URL: "https://example.com/one", Title: "One"}}); err != nil {
				t.Fatal(err)
			}
		}
	}
	lists, err := s.lists(t.Context())
	var labels []string
	for _, each := range lists {
		labels = append(labels, each.Name())
	}
	if want := []string{"A / Same / Twin", "B / Same / Twin", "Imported / Bar / Old", "Imported / Reading", "Reading", "Empty"}; err != nil || !slices.Equal(labels, want) {
		t.Errorf("got %q, %v", labels, err)
	}
}

func TestSidebarListsEveryFollowedSubreddit(t *testing.T) {
	s := open(t, func(st *store.Store) []integration.Integration {
		return []integration.Integration{reddit.New(config.Redlib{}, http.DefaultClient, st)}
	})
	today := store.Midnight(time.Now())
	for n, section := range []string{"Beta", "Beta", "Beta", "alpha", "stray"} {
		if err := s.store.Save(t.Context(), store.Item{Source: "reddit", ExternalID: fmt.Sprint(n), Title: "A post", Section: section, At: today}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.store.Read(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	reddit := func(sub, cookie string) (place, []string) {
		request := httptest.NewRequest(http.MethodGet, "/", nil)
		request.Header.Set("Cookie", cookie)
		sections, err := s.places(request, view{Source: "reddit", Sub: sub}, "News", today)
		if err != nil {
			t.Fatal(err)
		}
		news := sections[0].Places
		last := news[len(news)-1]
		var labels []string
		for _, p := range last.Places {
			label := fmt.Sprint(p.Label, " ", p.Count)
			if p.Current {
				label += " current"
			}
			labels = append(labels, label)
		}
		return last, labels
	}

	if _, got := reddit("", ""); !slices.Equal(got, []string{"r/Beta 2", "r/alpha 1", "r/stray 1"}) {
		t.Errorf("got %q before Redlib is read", got)
	}
	if err := s.store.SetSetting(t.Context(), "subreddits", "quiet beta Alpha"); err != nil {
		t.Fatal(err)
	}
	if got, labels := reddit("BETA", ""); got.Count != 4 || got.Current || got.Folded || !slices.Equal(labels, []string{"r/beta 2 current", "r/Alpha 1", "r/quiet 0"}) {
		t.Errorf("got %+v", got)
	}
	if got, labels := reddit("other", "reddit=folded"); !got.Folded || !slices.Equal(labels, []string{"r/beta 2", "r/Alpha 1", "r/other 0 current", "r/quiet 0"}) {
		t.Errorf("got %+v", got)
	}
}

func TestTiersAreTheSmallestTopOfTheDay(t *testing.T) {
	for _, test := range []struct{ stories, ten, twenty, half int }{{0, 0, 0, 0}, {5, 5, 0, 0}, {30, 10, 10, 0}, {61, 10, 10, 11}} {
		var day []store.Item
		for n := range test.stories {
			day = append(day, store.Item{ID: int64(n + 1), Source: "hn", Points: n + 1, Homepage: n%2 == 0, Read: n%3 == 0, Score: n % 100})
		}
		day = append(day, store.Item{ID: 1000, Source: "hn"}) // One without points is in none.
		got := tiers(day)
		counts := map[string]int{}
		for _, tier := range got {
			counts[tier]++
		}
		if counts["10"] != test.ten || counts["20"] != test.twenty || counts["half"] != test.half || got[1000] != "" {
			t.Errorf("%d stories: got %v", test.stories, counts)
		}
		// Each filter keeps just the stories in its tier and those above.
		for filter, within := range map[string][]string{"10": {"10"}, "20": {"10", "20"}, "half": {"10", "20", "half"}} {
			kept, _ := (view{Source: "hn", Top: filter}).choose(day)
			for _, i := range kept {
				if !slices.Contains(within, got[i.ID]) {
					t.Errorf("%d stories: %s keeps %d, which is in %q", test.stories, filter, i.Points, got[i.ID])
				}
			}
		}
	}
}
