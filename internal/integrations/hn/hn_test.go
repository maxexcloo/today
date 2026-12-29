package hn_test

import (
	"fmt"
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
