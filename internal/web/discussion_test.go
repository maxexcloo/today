package web_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/store"
	"github.com/maxexcloo/today/internal/web"
)

func TestSlowCommentsDoNotHoldUpTheirPage(t *testing.T) {
	defer web.WaitForThreads(50 * time.Millisecond)()
	l := apptest.New(t)
	hang := make(chan struct{})
	redlib := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		select {
		case <-hang:
		case <-time.After(3 * time.Second):
		}
	}))
	defer redlib.Close()
	defer close(hang)
	l.SetRedlib(redlib.URL)
	const path = "/r/one/comments/abc/a_post/"
	if err := l.Store.Save(t.Context(), store.Item{Source: "reddit", ExternalID: "abc", Title: "A post", URL: "https://reddit.example" + path, DiscussionURL: "https://reddit.example" + path, Section: "one", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	if page := l.Page(path); !strings.Contains(page, "A post") || !strings.Contains(page, `<a href="`+path+`">Retry</a>`) || time.Since(started) > 2*time.Second {
		t.Errorf("after %v got %s", time.Since(started), page)
	}
}
