package miniflux_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/store"
)

func TestHeldVideosAreMatchedToChannels(t *testing.T) {
	l, m := apptest.WithChannels(t)
	l.Feeds(false)
	for external, want := range map[string]string{"10": "UCone", "11": "UCtwo", "12": "UCnew", "13": "UCown", "14": "", "2": ""} {
		items, err := l.Items(t.Context(), "source = 'youtube' AND external_id = ?", external)
		if err != nil || len(items) != 1 || items[0].Channel != want {
			t.Errorf("video %s: got %+v, %v, want %q", external, items, err, want)
		}
	}
	l.ExpectUnder("/youtube", "/channel/UCnew New Name 1", "/channel/UCown Own Title 1", "/channel/UCone Twins 1", "/channel/UCtwo Twins 1")
	page := l.Page("/channel/UCtwo")
	if !strings.Contains(page, "<title>Twins · Today</title>") || !strings.Contains(page, "Video 11") || strings.Contains(page, "Video 10") || !strings.Contains(page, `<a href="/channel/UCtwo">Twins</a>`) {
		t.Errorf("got %s", page)
	}

	// Old entries are gone over only once, and a new one names its channel itself.
	asked := m.Asked
	m.Entries[20] = &apptest.Entry{URL: store.VideoURL("v20"), Status: "unread", Changed: m.Clock, Feed: apptest.FeedOf("UCone", "Twins")}
	l.Feeds(false)
	if m.Asked-asked > 3 {
		t.Errorf("asked for entries %d more times", m.Asked-asked)
	}
	if page := l.Page("/channel/UCone"); !strings.Contains(page, "v20") {
		t.Errorf("got %s", page)
	}
}

func TestChannelsAreKeptUnlessTheirListIsWhole(t *testing.T) {
	l, m := apptest.WithChannels(t)
	l.Feeds(false)
	all := apptest.Under(l.Page("/youtube"))
	held := m.Feeds
	m.Feeds = nil
	l.Feeds(false)
	l.ExpectUnder("/youtube", all...)
	m.Down = true
	l.Feeds(true)
	l.ExpectUnder("/youtube", all...)
	m.Down, m.Feeds = false, held[:2]
	l.Feeds(false)
	l.ExpectUnder("/youtube", "/channel/UCone Twins 1", "/channel/UCtwo Twins 1")

	// A channel no longer followed keeps its page while a video from it is held.
	if code := l.Code("/channel/UCown"); code != http.StatusOK {
		t.Errorf("got %d", code)
	}
	for _, path := range []string{"/channel/UCother", "/channel/twins", "/podcasts/" + apptest.UUID(1)} {
		if code := l.Code(path); code != http.StatusNotFound {
			t.Errorf("%s: got %d", path, code)
		}
	}
}
