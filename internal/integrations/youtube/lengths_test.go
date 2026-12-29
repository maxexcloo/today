package youtube_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/integrations/youtube"
	"github.com/maxexcloo/today/internal/store"
)

func TestLengthsAreInSeconds(t *testing.T) {
	for length, want := range map[string]int{
		"PT45S": 45, "PT12M34S": 754, "PT1H0M0S": 3600, "PT1H2M3S": 3723, "PT2H": 7200, "P1DT2H": 93600, "P1W2D": 777600, "PT0S": 0, "P0D": 0,
		"": 0, "P": 0, "PT": 0, "45": 0, "12:34": 0, "T45S": 0, "PT-5S": 0, "PT1.5S": 0, "PT5S ": 0, "PT99999999999999999999S": 0, "PT3S2M": 0,
	} {
		if got := youtube.Seconds(length); got != want {
			t.Errorf("%q is %d, want %d", length, got, want)
		}
	}
}

func TestLengthsAreAskedForOnce(t *testing.T) {
	l := apptest.WithLists(t)
	l.YouTube.Lengths = map[string]string{"video": "PT12M34S", "live": "P0D"}
	var items []store.Item
	for n := range 160 {
		video := fmt.Sprint("v", n)
		if n == 3 {
			video = "live"
		} else if n != 4 { // It was deleted.
			l.YouTube.Lengths[video] = "PT1M"
		}
		items = append(items, store.Item{Source: "youtube", ExternalID: video, Title: video, URL: store.VideoURL(video), At: time.Now().Add(-time.Duration(n+1) * time.Hour)})
	}
	if err := l.Store.Save(t.Context(), items...); err != nil {
		t.Fatal(err)
	}
	l.YouTube.Entries["entry"] = "elsewhere"
	l.YouTube.Lengths["elsewhere"] = "PT1H2M3S"
	l.Sync(false)
	expect := func(asked ...int) {
		t.Helper()
		l.YouTube.Timed = nil
		if err := l.App.YouTube.ReadLengths(t.Context()); err != nil {
			t.Fatal(err)
		}
		var got []int
		for _, videos := range l.YouTube.Timed {
			got = append(got, len(videos))
		}
		if fmt.Sprint(got) != fmt.Sprint(asked) {
			t.Errorf("asked for %v at once, want %v", got, asked)
		}
	}
	expect(50, 50, 50)
	if l.YouTube.Timed != nil && l.YouTube.Timed[0][0] != "video" {
		t.Errorf("began with %v", l.YouTube.Timed[0])
	}
	expect(12)
	expect()
	if got := l.Item(2).Length; got != 754 {
		t.Errorf("got %d", got)
	}
	for video, want := range map[string]int{"live": 0, "v4": 0, "v159": 60, "elsewhere": 3723} {
		if got := l.Count(`SELECT IFNULL(SUM(length), -1) FROM video_lengths WHERE url = '` + store.VideoURL(video) + `'`); got != want {
			t.Errorf("%s has %d, want %d", video, got, want)
		}
	}
}

func TestLengthsWaitForAnAnswer(t *testing.T) {
	l := apptest.WithLists(t)
	l.YouTube.Lengths = map[string]string{"video": "PT45S"}
	for name, fails := range map[string]*bool{"down": &l.YouTube.Down, "out of allowance": &l.YouTube.Spent, "broken": &l.YouTube.Broken} {
		*fails = true
		if err := l.App.YouTube.ReadLengths(t.Context()); err == nil {
			t.Errorf("%s: no error", name)
		}
		if n := l.Count(`SELECT COUNT(*) FROM video_lengths`); n != 0 {
			t.Errorf("%s: kept %d", name, n)
		}
		*fails = false
	}
	if err := l.App.YouTube.SyncAll(t.Context()); err != nil || l.Item(2).Length != 45 {
		t.Errorf("got %+v, %v", l.Item(2), err)
	}
}
