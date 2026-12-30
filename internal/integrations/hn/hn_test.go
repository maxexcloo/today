package hn_test

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/integrations/hn"
	"github.com/maxexcloo/today/internal/store"
)

const (
	api    = "https://hacker-news.firebaseio.com/v0"
	search = "https://hn.algolia.com/api/v1"
)

func TestFrontPageIsSaved(t *testing.T) {
	l := apptest.New(t)
	l.Web = map[string]string{
		api + "/topstories.json": `[1,2,3,4]`,
		api + "/item/1.json":     `{"id":1,"title":"A story","url":"https://example.com/story","score":5,"descendants":2,"time":1200000000}`,
		api + "/item/2.json":     `{"id":2,"title":"Ask: a question","score":3,"time":1200000000}`,
		api + "/item/3.json":     `{"id":3,"title":"Gone","dead":true,"time":1200000000}`,
		api + "/item/4.json":     `null`,
	}
	for range 2 {
		if err := hn.Update(l.App.HackerNews, t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	items, err := l.Items(t.Context(), "TRUE")
	if err != nil || len(items) != 2 {
		t.Fatalf("got %+v, %v", items, err)
	}
	for _, i := range items {
		if want := map[string]string{"1": "https://example.com/story", "2": store.HackerNewsThread + "2"}[i.ExternalID]; i.URL != want || time.Since(i.At) > time.Minute {
			t.Errorf("got %+v", i)
		}
	}
	delete(l.Web, api+"/topstories.json")
	if err := hn.Update(l.App.HackerNews, t.Context()); err == nil {
		t.Error("a missing front page worked")
	}
}

func TestHomepageIsTheLatestTop30(t *testing.T) {
	l := apptest.New(t)
	l.Web = map[string]string{}
	front := func(first, last int) string {
		var ids []string
		for id := first; id <= last; id++ {
			ids = append(ids, fmt.Sprint(id))
			l.Web[fmt.Sprintf("%s/item/%d.json", api, id)] = fmt.Sprintf(`{"id":%d,"title":"Story %d","score":5,"time":1200000000}`, id, id)
		}
		return "[" + strings.Join(ids, ",") + "]"
	}
	expect := func(when string, first, last int) {
		t.Helper()
		items, err := l.Items(t.Context(), "TRUE")
		if err != nil {
			t.Fatal(err)
		}
		var got, want []string
		for _, i := range items {
			if i.Homepage {
				got = append(got, i.ExternalID)
			}
		}
		for id := first; id <= last; id++ {
			want = append(want, fmt.Sprint(id))
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%s: got %v, want %v", when, got, want)
		}
	}
	l.Web[api+"/topstories.json"] = front(1, 40)
	if err := hn.Update(l.App.HackerNews, t.Context()); err != nil {
		t.Fatal(err)
	}
	expect("at first", 1, 30)
	l.Web[api+"/topstories.json"] = front(21, 50)
	if err := hn.Update(l.App.HackerNews, t.Context()); err != nil {
		t.Fatal(err)
	}
	expect("once it changed", 21, 50)
	for _, empty := range []string{"[]", "null"} {
		l.Web[api+"/topstories.json"] = empty
		if err := hn.Update(l.App.HackerNews, t.Context()); err != nil {
			t.Fatal(err)
		}
		expect("after "+empty, 21, 50)
	}
	l.Web[api+"/topstories.json"] = front(60, 70)
	delete(l.Web, api+"/item/70.json")
	if err := hn.Update(l.App.HackerNews, t.Context()); err == nil {
		t.Error("a missing story worked")
	}
	expect("after a story failed", 60, 69)
	if n := l.Count(`SELECT COUNT(*) FROM items WHERE CAST(external_id AS INTEGER) BETWEEN 60 AND 70`); n != 10 {
		t.Errorf("%d of the other 10 were saved", n)
	}
	l.Web[api+"/topstories.json"] = front(60, 70)
	if err := hn.Update(l.App.HackerNews, t.Context()); err != nil {
		t.Fatal(err)
	}
	expect("once it no longer fails", 60, 70)
	delete(l.Web, api+"/topstories.json")
	if err := hn.Update(l.App.HackerNews, t.Context()); err == nil {
		t.Error("a missing front page worked")
	}
	expect("after an error", 60, 70)
}

func TestThreadIsCleaned(t *testing.T) {
	l := apptest.New(t)
	l.Web = map[string]string{search + "/items/1": `{"text":"<p>Asking<script>x</script>","children":[
		{"author":"one","text":"A reply<script>x</script>","children":[{"author":"two","text":"Another"}]},{"author":"gone","text":""}]}`}
	thread, err := l.App.HackerNews.Thread(t.Context(), store.Item{Source: "hn", ExternalID: "1"})
	if err != nil || thread.Count() != 2 || len(thread.Replies) != 1 || thread.Replies[0].Replies[0].Author != "two" {
		t.Fatalf("got %+v, %v", thread, err)
	}
	if body := string(thread.Body + thread.Replies[0].Body); strings.Contains(body, "script") || !strings.Contains(body, "Asking") {
		t.Errorf("got %s", body)
	}
}

func TestThreadMarksQuotesAndThePoster(t *testing.T) {
	l := apptest.New(t)
	l.Web = map[string]string{search + "/items/1": `{"author":"maker","children":[
		{"author":"maker","text":"&gt; Said <i>before</i><script>x</script><p>Mine, as 2 &gt; 1<p>&gt;Again</p>"},{"author":"other","text":"Plain<p><pre><code>  &gt; code</code></pre>"}]}`}
	thread, err := l.App.HackerNews.Thread(t.Context(), store.Item{Source: "hn", ExternalID: "1"})
	if err != nil || len(thread.Replies) != 2 || !thread.Replies[0].Poster || thread.Replies[1].Poster {
		t.Fatalf("got %+v, %v", thread, err)
	}
	for n, want := range []string{
		"<blockquote>Said <i>before</i></blockquote><p>Mine, as 2 &gt; 1<blockquote>Again</blockquote>",
		"<p>Plain<p><pre><code>  &gt; code</code></pre>",
	} {
		if got := string(thread.Replies[n].Body); got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
}

// withThreads has threads in Karakeep only, the first saved last, and a front page of one story.
func withThreads(t *testing.T, ids ...int) *apptest.Test {
	l := apptest.New(t)
	l.Web = map[string]string{api + "/topstories.json": `[1]`, api + "/item/1.json": `{"id":1,"title":"A story","score":5,"time":1200000000}`}
	var entries []store.Entry
	var keys []string
	for n, id := range ids {
		key := fmt.Sprint("bookmark", id)
		keys = append(keys, key)
		entries = append(entries, store.Entry{Key: key, URL: store.HackerNewsThread + fmt.Sprint(id), Title: "A thread", At: time.Now().Add(-time.Duration(n) * time.Hour)})
	}
	if err := l.Store.SetKept(t.Context(), entries, keys); err != nil {
		t.Fatal(err)
	}
	return l
}

// updated are the IDs asked for in an update, but for the front page's story.
func updated(l *apptest.Test, wantError bool) []string {
	l.Helper()
	l.Asked = nil
	if err := hn.Update(l.App.HackerNews, l.Context()); (err != nil) != wantError {
		l.Fatalf("got %v", err)
	}
	var ids []string
	for _, address := range l.Asked {
		if id, ok := strings.CutPrefix(strings.TrimSuffix(address, ".json"), api+"/item/"); ok && id != "1" {
			ids = append(ids, id)
		}
	}
	return ids
}

// numbered checks a saved thread's points and comments.
func numbered(l *apptest.Test, id string, points, comments int) {
	l.Helper()
	numbers, err := l.Store.ThreadNumbers(l.Context(), []string{id})
	if err != nil || numbers[id].Points != points || numbers[id].Comments != comments {
		l.Errorf("%s has %+v, %v, want %d and %d", id, numbers[id], err, points, comments)
	}
}

func TestSavedThreadsAreAskedForAFewAtATime(t *testing.T) {
	l := withThreads(t, 77, 71, 76, 72, 75, 73, 74, 1)
	for id := 71; id <= 77; id++ {
		l.Web[fmt.Sprintf("%s/item/%d.json", api, id)] = fmt.Sprintf(`{"id":%d,"title":"Thread","score":%d,"descendants":2,"time":1200000000}`, id, id)
	}
	for n, want := range [][]string{{"77", "71", "76", "72", "75"}, {"73", "74"}, nil} {
		if got := updated(l, false); !slices.Equal(got, want) {
			t.Errorf("update %d asked for %v, want %v", n+1, got, want)
		}
	}
	numbered(l, "77", 77, 2)
	numbered(l, "74", 74, 2)
	numbered(l, "1", 5, 0) // Which is a story here.
	if n := l.Count(`SELECT COUNT(*) FROM items`); n != 1 {
		t.Errorf("reading them made %d items", n-1)
	}

	// Each is due again after 30 days.
	l.Do(`UPDATE hn_threads SET due = due - ?`, 29*24*60*60)
	if got := updated(l, false); got != nil {
		t.Errorf("asked for %v after 29 days", got)
	}
	l.Do(`UPDATE hn_threads SET due = due - ? WHERE external_id = '72'`, 24*60*60)
	l.Web[api+"/item/72.json"] = `{"id":72,"title":"Thread","score":90,"descendants":8,"time":1200000000}`
	if got := updated(l, false); !slices.Equal(got, []string{"72"}) {
		t.Errorf("asked for %v after 30 days", got)
	}
	numbered(l, "72", 90, 8)
}

func TestSavedThreadThatIsGoneOrFailsKeepsItsNumbers(t *testing.T) {
	for name, test := range map[string]struct {
		answer string // "" for an error.
		days   int
	}{
		"gone": {"null", 30}, "dead": {`{"id":70,"title":"Thread","dead":true,"score":1}`, 30}, "failing": {"", 1},
	} {
		t.Run(name, func(t *testing.T) {
			l := withThreads(t, 70)
			answer := func(body string) {
				l.Web[api+"/item/70.json"] = body
				if body == "" {
					delete(l.Web, api+"/item/70.json")
				}
			}
			later := func(days int) { l.Do(`UPDATE hn_threads SET due = due - ?`, days*24*60*60) }
			expect := func(when string, wantError bool, want ...string) {
				t.Helper()
				if got := updated(l, wantError); !slices.Equal(got, want) {
					t.Errorf("%s: asked for %v, want %v", when, got, want)
				}
			}
			fails := test.answer == ""
			answer(test.answer)
			expect("at first", fails, "70")
			numbered(l, "70", 0, 0)
			expect("right after", false)
			later(test.days)
			answer(`{"id":70,"title":"Thread","score":34,"descendants":12,"time":1200000000}`)
			expect("once it is back", false, "70")
			numbered(l, "70", 34, 12)
			later(30)
			answer(test.answer)
			expect("a month on", fails, "70")
			numbered(l, "70", 34, 12)
			expect("right after that", false)
		})
	}
}

func TestReadingNumbersLeavesWhatTheReaderDid(t *testing.T) {
	l := withThreads(t, 70, 71)
	l.Web[api+"/item/70.json"] = `{"id":70,"title":"Another title","url":"https://example.com/old","score":34,"descendants":12,"time":1200000000}`
	l.Web[api+"/item/71.json"] = l.Web[api+"/item/70.json"]
	i, err := l.Store.Keep(t.Context(), store.Item{Source: "link", ExternalID: store.HackerNewsThread + "70", URL: store.HackerNewsThread + "70", Title: "A thread", At: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	l.Do(`UPDATE items SET read = 1, rating = -1 WHERE id = ?`, i.ID)
	l.Do(`INSERT INTO unsent (item_id, kind) VALUES (?, 'bookmark')`, i.ID)
	before, kept := l.Item(i.ID), l.Stored()
	if got := updated(l, false); !slices.Equal(got, []string{"70", "71"}) {
		t.Errorf("asked for %v", got)
	}
	if after := l.Item(i.ID); after != before || !after.Read || after.Rating != -1 {
		t.Errorf("got %+v, want %+v", after, before)
	}
	kept["items"]++ // The front page's.
	kept["hn_homepage"]++
	kept["hn_threads"] += 2
	if got := l.Stored(); !maps.Equal(got, kept) {
		t.Errorf("got %v, want %v", got, kept)
	}
}

func TestRecentStoriesAreRefreshedHourly(t *testing.T) {
	l := apptest.New(t)
	l.Web = map[string]string{
		api + "/topstories.json": `[]`,
		api + "/item/1.json":     `{"id":1,"title":"A story","score":5,"time":1200000000}`,
	}
	if err := l.Store.Save(t.Context(), store.Item{Source: "hn", ExternalID: "1", Title: "A story", URL: "https://example.com/story", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	expect := func(when string, want int) {
		t.Helper()
		l.Asked = nil
		if err := hn.Update(l.App.HackerNews, t.Context()); err != nil {
			t.Fatal(err)
		}
		if got := len(l.Asked) - 1; got != want {
			t.Errorf("%s: asked for %d stories, want %d", when, got, want)
		}
	}
	expect("at first", 1)
	expect("moments later", 0)
	l.App.HackerNews.Pass(time.Hour)
	expect("an hour later", 1)
}
