package karakeep_test

import (
	"context"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/config"
	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
)

func syncTabs(t *apptest.Test, wantError bool) {
	t.Helper()
	if err := t.App.Karakeep.SyncTabs(t.Context()); (err != nil) != wantError {
		t.Fatalf("got %v", err)
	}
}

func TestSyncedTabCountsOnce(t *testing.T) {
	l := apptest.WithTabs(t)
	l.Karakeep.Tabs.Bookmarks["tab"] = "https://example.com/story"
	syncTabs(l, false)
	if !l.Opened(1) || l.Item(2).Read {
		t.Fatalf("got %+v and %+v", l.Item(1), l.Item(2))
	}
	l.Do(`UPDATE items SET read = 0`)
	syncTabs(l, false)
	delete(l.Karakeep.Tabs.Bookmarks, "tab")
	l.Karakeep.Tabs.Bookmarks["other"] = "https://example.com/other"
	syncTabs(l, false)
	if l.Item(1).Read {
		t.Error("the same tab marked it as read again")
	}
	l.Karakeep.Tabs.Bookmarks["again"] = "https://example.com/story"
	syncTabs(l, false)
	if !l.Opened(1) {
		t.Error("opening it again didn't count")
	}
	// Closing it leaves the item read.
	clear(l.Karakeep.Tabs.Bookmarks)
	syncTabs(l, false)
	if !l.Opened(1) {
		t.Error("closing the tab marked it as unread")
	}
}

func TestSyncedTabOpensWhatWasSkipped(t *testing.T) {
	l := apptest.WithTabs(t)
	if err := l.Store.Skip(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	l.Karakeep.Tabs.Bookmarks["tab"] = "https://news.ycombinator.com/item?id=1"
	l.Do(`UPDATE items SET discussion_url = 'https://news.ycombinator.com/item?id=1' WHERE id = 1`)
	syncTabs(l, false)
	if !l.Opened(1) {
		t.Error("it still counts as only passed over")
	}
}

func TestItemArrivingAfterItsTabIsRead(t *testing.T) {
	l := apptest.WithTabs(t)
	l.Karakeep.Tabs.Bookmarks["tab"] = "https://example.com/late"
	syncTabs(l, false)
	delete(l.Karakeep.Tabs.Bookmarks, "tab") // It was still opened.
	late := store.Item{Source: "feed", ExternalID: "9", Title: "Late", URL: "https://example.com/late", At: time.Now()}
	i, err := l.Store.Keep(t.Context(), late)
	if err != nil {
		t.Fatal(err)
	}
	syncTabs(l, false)
	if !l.Opened(i.ID) {
		t.Fatal("it wasn't marked as read")
	}
	l.Do(`UPDATE items SET read = 0`)
	if _, err := l.Store.Keep(t.Context(), late); err != nil {
		t.Fatal(err)
	}
	syncTabs(l, false)
	if l.Item(i.ID).Read {
		t.Error("fetching it again marked it as read again")
	}
}

func TestSyncedTabMatchesEveryFormOfAnAddress(t *testing.T) {
	const post, thread = "https://reddit.example/r/Example/comments/abc1/a_post/", "https://news.ycombinator.com/item?id=70"
	for _, test := range []struct {
		tab, link, comments string
		want                bool
	}{
		{"https://example.com/", "https://example.com", "", true},
		{"https://example.com/page", "https://example.com/page/", "", true},
		{"https://example.com/page?id=1", "https://example.com/page?id=2", "", false},
		{"https://example.com/other", "https://example.com/page", "", false},
		{"", "https://example.com/page", "", false},
		{"https://news.ycombinator.com/item?id=70#71", "https://example.com/page", thread, true},
		{"https://news.ycombinator.com/item?id=71", "https://example.com/page", thread, false},
		{"https://news.ycombinator.com/", "https://example.com/page", thread, false},
		{"https://www.reddit.com/r/example/comments/abc1/a_post/?sort=new", "https://example.com/page", post, true},
		{"https://old.reddit.com/r/Example/comments/abc1/", post, post, true},
		{"https://www.reddit.com/comments/abc1", post, post, true},
		{"https://redd.it/abc1", post, post, true},
		{post, post, post, true},
		{"https://www.reddit.com/r/Example/comments/abc2/a_post/", post, post, false},
		{"https://www.reddit.com/r/Example/", post, post, false},
		{"https://youtu.be/one?t=30", store.VideoURL("one"), "", true},
		{"https://m.youtube.com/watch?v=one&t=30s", store.VideoURL("one"), "", true},
		{"https://www.youtube.com/shorts/one", store.VideoURL("one"), "", true},
		{store.VideoURL("two"), store.VideoURL("one"), "", false},
		{"https://www.youtube.com/", store.VideoURL("one"), "", false},
	} {
		l := apptest.WithTabs(t)
		i, err := l.Store.Keep(t.Context(), store.Item{Source: "feed", ExternalID: "9", Title: "An item", URL: test.link, DiscussionURL: test.comments, At: time.Now()})
		if err != nil {
			t.Fatal(err)
		}
		l.Karakeep.Tabs.Bookmarks["tab"] = test.tab
		syncTabs(l, false)
		if l.Opened(i.ID) != test.want {
			t.Errorf("%q marks %q with %q: %t", test.tab, test.link, test.comments, !test.want)
		}
	}
}

func TestBadAnswerForTabsChangesNothing(t *testing.T) {
	l := apptest.WithTabs(t)
	k := l.Karakeep.Tabs
	k.Bookmarks["old"] = "https://example.com/story"
	syncTabs(l, false)
	k.Bookmarks["new"] = store.VideoURL("video")
	before := l.Stored()
	for name, set := range map[string]func(bool){
		"an error": func(on bool) { k.Down = on }, "an empty answer": func(on bool) { k.Empty = on }, "a partial answer": func(on bool) { k.Partial = on },
	} {
		set(true)
		syncTabs(l, name != "an empty answer")
		set(false)
		if !l.Opened(1) || l.Item(2).Read || !maps.Equal(l.Stored(), before) {
			t.Errorf("%s changed something: %+v and %+v", name, l.Item(1), l.Item(2))
		}
	}
	syncTabs(l, false)
	if !l.Opened(2) {
		t.Error("the tab was lost")
	}
}

func TestTabsAreNeverWrittenTo(t *testing.T) {
	l := apptest.WithTabs(t)
	l.Karakeep.Tabs.Bookmarks["tab"] = "https://example.com/story"
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		if err := l.App.Karakeep.WriteToTabs(t.Context(), method, "/bookmarks/tab"); err == nil {
			t.Errorf("%s was sent", method)
		}
	}
	if len(l.Karakeep.Tabs.Asked) != 0 {
		t.Fatalf("asked for %q", l.Karakeep.Tabs.Asked)
	}
	// Whatever is pressed on what a tab opened goes to the first account.
	syncTabs(l, false)
	l.Mark("1")
	l.SyncAll(false)
	l.Holds("new", true)
	l.Mark("0")
	l.SyncAll(false)
	l.Holds("new", false)
	syncTabs(l, false)
	if got := slices.Compact(l.Karakeep.Tabs.Asked); !slices.Equal(got, []string{"GET /api/v1/bookmarks"}) || len(l.Karakeep.Tabs.Bookmarks) != 1 {
		t.Errorf("asked for %q, leaving %v", got, l.Karakeep.Tabs.Bookmarks)
	}
}

func TestTabsShowNowhere(t *testing.T) {
	l := apptest.WithTabs(t)
	l.SyncAll(false)
	before := l.Stored()
	l.Karakeep.Tabs.Bookmarks = map[string]string{"tab": "https://example.com/story", "away": "https://example.com/private-tab"}
	syncTabs(l, false)
	l.SyncAll(false)
	after := l.Stored()
	if after["tabs"] != 2 {
		t.Errorf("%d tabs are stored", after["tabs"])
	}
	for _, table := range []string{"tabs", "sqlite_sequence"} { // The other is SQLite's own.
		delete(before, table)
		delete(after, table)
	}
	if !maps.Equal(after, before) {
		t.Errorf("got %v, want %v", after, before)
	}
	l.Rated(1, 0)
	if i := l.Item(1); i.Bookmarked != 0 || i.Listed {
		t.Errorf("got %+v", i)
	}
	for _, path := range []string{"/", "/hn", "/saved", "/saved?source=karakeep", "/search?q=private-tab", "/search?q=private-tab&in=saved", "/api/saved"} {
		if page := l.Page(path); l.Code(path) != http.StatusOK || strings.Contains(page, "example.com/private-tab") {
			t.Errorf("%s shows a tab", path)
		}
	}
	if found := l.Find("story", "saved"); len(found) != 0 {
		t.Errorf("Saved has %q", found)
	}
}

func TestTabsReachMiniflux(t *testing.T) {
	l, m := apptest.WithFeeds(t)
	l.Karakeep.Tabs = &apptest.Karakeep{Bookmarks: map[string]string{"tab": "https://example.com/entry"}}
	l.Config.KarakeepTabs = config.Service{Key: "tabs", URL: l.Config.Karakeep.URL}
	l.Build()
	syncTabs(l, false)
	status := func() string {
		m.Lock()
		defer m.Unlock()
		return m.Entries[3].Status + " " + m.Entries[2].Status
	}
	for deadline := time.Now().Add(10 * time.Second); status() != "read unread"; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("Miniflux has %s", status())
		}
	}
	// Marked as unread there, it stays so.
	for deadline := time.Now().Add(10 * time.Second); l.Count(`SELECT COUNT(*) FROM unsent`) != 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the press is still to be sent")
		}
	}
	l.Feeds(false)
	m.Change(3, func(e *apptest.Entry) { e.Status = "unread" })
	l.Feeds(false)
	syncTabs(l, false)
	if l.Item(3).Read {
		t.Error("the same tab marked it as read again")
	}
}

func TestSettingsShowsTabsUnderKarakeep(t *testing.T) {
	l := apptest.WithTabs(t)
	if page := l.Page("/settings"); strings.Count(page, "Synced Tabs Not Yet Synced") != 1 {
		t.Errorf("got %s", page)
	}
	l.Karakeep.Tabs.Bookmarks["tab"] = "https://example.com/story"
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	since := func(started time.Time) integration.Status {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			if s := l.App.Karakeep.Extras()[0]; s.Updated.After(started) {
				return s
			}
			if time.Now().After(deadline) {
				t.Fatal("the tabs weren't read")
			}
		}
	}
	started := time.Now()
	l.App.Karakeep.Start(ctx)
	since(started)
	if !l.Opened(1) || !strings.Contains(l.Page("/settings"), "Synced Tabs Updated <time") {
		t.Errorf("got %s", l.Page("/settings"))
	}
	asked := time.Now()
	l.App.Karakeep.SyncNow()
	since(asked)
}

func TestTabsThatFailAreToldApart(t *testing.T) {
	l := apptest.WithTabs(t)
	l.Config.KarakeepTabs.Key = "hidden-key"
	l.Build()
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	l.App.Karakeep.Start(ctx)
	for deadline := time.Now().Add(10 * time.Second); !l.App.Karakeep.Extras()[0].Failed || l.App.Karakeep.Status().Updated.IsZero(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("it didn't fail")
		}
	}
	page := l.Page("/settings")
	if !strings.Contains(page, "Synced Tabs Not Updating: answered 401 Unauthorized") || strings.Contains(page, "hidden-key") || !strings.Contains(page, `data-service="karakeep" open`) {
		t.Errorf("got %s", page)
	}
	if s := l.App.Karakeep.Status(); s.Failed {
		t.Errorf("the first account failed too: %+v", s)
	}
}

func TestWithoutAKeyThereAreNoTabs(t *testing.T) {
	l := apptest.WithLists(t)
	l.Karakeep.Tabs = &apptest.Karakeep{Bookmarks: map[string]string{"tab": "https://example.com/story"}}
	if extras := l.App.Karakeep.Extras(); len(extras) != 0 {
		t.Errorf("got %+v", extras)
	}
	if page := l.Page("/settings"); strings.Contains(page, "Synced Tabs") {
		t.Errorf("got %s", page)
	}
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	started := time.Now()
	l.App.Karakeep.Start(ctx)
	l.App.Karakeep.SyncNow()
	for deadline := started.Add(10 * time.Second); !l.App.Karakeep.Status().Updated.After(started); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("Karakeep wasn't read")
		}
	}
	if s := l.App.Karakeep.Status(); s.Failed || l.Item(1).Read || len(l.Karakeep.Tabs.Asked) != 0 {
		t.Errorf("got %+v and %q", s, l.Karakeep.Tabs.Asked)
	}
}
