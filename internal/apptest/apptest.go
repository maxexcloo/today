// Package apptest runs the whole app against made-up services, for the tests of its parts. Nothing here
// reaches the internet, and no loop runs unless a test starts one.
package apptest

import (
	"context"
	"database/sql"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/config"
	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/integrations"
	"github.com/maxexcloo/today/internal/store"
	"github.com/maxexcloo/today/internal/web"
)

// Opened is the condition for an item that was opened, and not only skipped over.
const Opened = `read = 1 AND id NOT IN (SELECT item_id FROM skipped)`

// Test is the app with a database of its own.
type Test struct {
	*testing.T
	App    *integrations.All
	Config config.Config // Build applies a change to it.
	DB     *sql.DB       // The same database, for what the store has no method for.
	Store  *store.Store
	Web    map[string]string // The internet's pages, by address without the query. Others aren't found.
	Asked  []string          // What of the internet was asked for.

	Karakeep *Karakeep // Nil without WithLists, as is the next.
	YouTube  *YouTube

	asking     sync.Mutex
	handler    http.Handler
	StremioAPI string // Where the made-up Stremio is, as the next is for YouTube.
	YouTubeAPI string
}

// New is the app with nothing in it and only what needs no setting up.
func New(t *testing.T) *Test {
	a := &Test{T: t, Config: config.Config{Redlib: config.Redlib{PublicURL: "https://reddit.example"}}}
	a.Open(filepath.Join(t.TempDir(), "today.db"))
	return a
}

// Open uses another database.
func (t *Test) Open(path string) {
	t.Helper()
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	t.DB, t.Store = db, st
	t.Build()
}

// Build makes the integrations and pages again from the settings, as starting the app does.
func (t *Test) Build() {
	client := &http.Client{Transport: internet{t}}
	t.App = integrations.New(t.Config, client, t.Store)
	t.App.Reddit.Pause = 0
	// None is reached unless a test says where.
	t.App.PocketCasts.API, t.App.Stremio.API, t.App.Stremio.Cinemeta, t.App.YouTube.API = "http://127.0.0.1:1", "http://127.0.0.1:1", "http://127.0.0.1:1", "http://127.0.0.1:1"
	if t.StremioAPI != "" {
		t.App.Stremio.API, t.App.Stremio.Cinemeta = t.StremioAPI, t.StremioAPI
	}
	if t.YouTubeAPI != "" {
		t.App.YouTube.API = t.YouTubeAPI
	}
	t.handler = web.New(web.Options{Client: client, Files: os.DirFS(Root(t.T)), Registry: t.App.Registry, Store: t.Store})
}

// SetMiniflux sets Miniflux up at an address.
func (t *Test) SetMiniflux(address string) {
	t.Config.Miniflux = config.Service{Key: "key", URL: address}
	t.Build()
}

// SetModel sets a model up at an address.
func (t *Test) SetModel(address string) {
	t.Config.OpenAI = config.OpenAI{Key: "key", Model: "model", URL: address}
	t.Build()
}

// SetRedlib sets where Redlib is.
func (t *Test) SetRedlib(address string) {
	t.Config.Redlib.URL = address
	t.Build()
}

// Handler is the pages.
func (t *Test) Handler() http.Handler { return t.handler }

// internet answers for Web, and for the servers that tests run.
type internet struct{ t *Test }

func (i internet) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Hostname() == "127.0.0.1" {
		return http.DefaultTransport.RoundTrip(r)
	}
	address := *r.URL
	address.RawQuery = ""
	i.t.asking.Lock()
	defer i.t.asking.Unlock()
	i.t.Asked = append(i.t.Asked, address.String())
	body, ok := i.t.Web[address.String()]
	code := http.StatusOK
	if !ok {
		code = http.StatusNotFound
	}
	return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

// WithLists has a story as item 1 and a video as item 2, both in no list, with Karakeep and YouTube
// connected.
func WithLists(t *testing.T) *Test {
	k := &Karakeep{Bookmarks: map[string]string{}, Lists: map[string][]string{"mine": nil, "nested": nil, "shared": nil, "smart": nil}}
	y := &YouTube{Entries: map[string]string{}, Ratings: map[string]string{}}
	karakeepServer, youtubeServer := httptest.NewServer(k), httptest.NewServer(y)
	t.Cleanup(karakeepServer.Close)
	t.Cleanup(youtubeServer.Close)
	l := New(t)
	l.Karakeep, l.YouTube, l.YouTubeAPI = k, y, youtubeServer.URL
	l.Config.Google = config.Google{ID: "id", Secret: "secret"}
	l.Config.Karakeep = config.Service{Key: "key", URL: karakeepServer.URL}
	l.Config.PublicURL = "https://today.example"
	l.Build()
	if err := l.Store.Save(t.Context(), store.Item{Source: "hn", ExternalID: "1", Title: "A story", URL: "https://example.com/story", At: time.Now()},
		store.Item{Source: "youtube", ExternalID: "2", Title: "A video", URL: "https://www.youtube.com/watch?v=video", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]string{"youtube-playlist": "behind-queue", "youtube-token": `{"access_token":"token"}`} {
		if err := l.Store.SetSetting(t.Context(), name, value); err != nil {
			t.Fatal(err)
		}
	}
	return l
}

// WithTabs is WithLists with a second account in Karakeep, holding nothing yet.
func WithTabs(t *testing.T) *Test {
	l := WithLists(t)
	l.Karakeep.Tabs = &Karakeep{Bookmarks: map[string]string{}}
	l.Config.KarakeepTabs = config.Service{Key: "tabs", URL: l.Config.Karakeep.URL}
	l.Build()
	return l
}

// WithPages is WithLists with some of the internet, and the lists read.
func WithPages(t *testing.T) *Test {
	l := WithLists(t)
	l.Web = map[string]string{
		"https://example.com/page": `<html><head><title>A &amp;
			page</title></head></html>`,
		"https://hacker-news.firebaseio.com/v0/item/70.json": `{"id":70,"type":"story","title":"An old story","url":"https://example.com/old","score":5,"descendants":2,"time":1200000000}`,
		"https://hacker-news.firebaseio.com/v0/item/71.json": `{"id":71,"type":"comment","text":"A comment","time":1200000000}`,
		"https://hn.algolia.com/api/v1/search": `{"nbPages":2,"hits":[
			{"objectID":"90","title":"A distant story","url":"https://example.com/distant","points":3,"num_comments":4,"created_at":"2015-01-02T03:04:05Z"},
			{"objectID":"1","title":"A story","url":"https://example.com/story","points":3,"num_comments":4,"created_at":"2015-01-02T03:04:05Z"},
			{"objectID":"91","title":"Ask: a question","points":3,"num_comments":4,"created_at":"2015-01-02T03:04:05Z"}]}`,
	}
	l.Sync(false)
	return l
}

// Root is the repository's folder.
func Root(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		if filepath.Dir(dir) == dir {
			t.Fatal("no go.mod above the test")
		}
		dir = filepath.Dir(dir)
	}
}

// Itoa is a number as text.
func Itoa(n int64) string { return strconv.FormatInt(n, 10) }

// Exec runs a statement.
func (t *Test) Exec(ctx context.Context, query string, args ...any) error {
	_, err := t.DB.ExecContext(ctx, query, args...)
	return err
}

// Items are those that meet a condition, newest first.
func (t *Test) Items(ctx context.Context, where string, args ...any) ([]store.Item, error) {
	rows, err := t.DB.QueryContext(ctx, `SELECT id FROM items WHERE `+where+` ORDER BY at DESC, id DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []store.Item
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		i, err := t.Store.Item(ctx, id)
		if err != nil {
			return nil, err
		}
		items = append(items, i)
	}
	return items, rows.Err()
}

// Lists are those that meet a condition.
func (t *Test) Lists(ctx context.Context, where string, args ...any) ([]store.List, error) {
	rows, err := t.DB.QueryContext(ctx, `SELECT id FROM lists WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	lists, err := t.Store.Lists(ctx, integration.Karakeep, integration.PocketCasts, integration.YouTube)
	return slices.DeleteFunc(lists, func(l store.List) bool { return !slices.Contains(ids, l.ID) }), err
}

// ListSync is how a service's lists are kept the same.
func (t *Test) ListSync(service string) *integration.ListSync {
	if service == integration.Karakeep {
		return t.App.Karakeep.ListSync
	}
	return t.App.YouTube.ListSync
}

// SyncLists reads a service's lists as if that were due, and sends the changes to them.
func (t *Test) SyncLists(service string) error {
	t.ListSync(service).Reset()
	return t.ListSync(service).Sync(t.Context())
}
