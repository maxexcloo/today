package apptest

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/maxexcloo/today/internal/config"
	"github.com/maxexcloo/today/internal/integration"
)

// BookKey is the made-up BookOrbit's key.
const BookKey = "hidden-bookorbit"

// BookOrbit answers as the service does, and only with its key.
type BookOrbit struct {
	sync.Mutex
	Active, Recent []string // The books that each query finds, as JSON.
	Libraries      string   // The answer listing them, as JSON.
	Broken         string   // What to answer the first of them with instead, when it isn't "".
	Down           bool     // Whether all fail, quoting the key.
	Cover          http.HandlerFunc
	Asked          []string // The bodies of the queries, and the paths of covers.
}

// ServeHTTP answers as the service does.
func (b *BookOrbit) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.Lock()
	defer b.Unlock()
	if r.Header.Get("Authorization") != "Bearer "+BookKey {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == "/api/v1/libraries" {
		if b.Down {
			http.Error(w, "refused "+BookKey, http.StatusBadGateway)
			return
		}
		io.WriteString(w, b.Libraries)
		return
	}
	if r.Method == http.MethodGet {
		b.Asked = append(b.Asked, r.URL.Path)
		b.Cover(w, r)
		return
	}
	body, _ := io.ReadAll(r.Body)
	b.Asked = append(b.Asked, string(body))
	if b.Down || r.Method != http.MethodPost || r.URL.Path != "/api/v1/books/query" {
		http.Error(w, "refused "+BookKey, http.StatusBadGateway)
		return
	}
	var query struct {
		Filter     *struct{}
		Pagination struct{ Page, Size int }
	}
	json.Unmarshal(body, &query)
	found := b.Recent
	if query.Filter != nil {
		if found = b.Active; b.Broken != "" {
			io.WriteString(w, b.Broken)
			return
		}
	}
	from := min(query.Pagination.Page*query.Pagination.Size, len(found))
	found = found[from:min(from+query.Pagination.Size, len(found))]
	io.WriteString(w, `{"items":[`+strings.Join(found, ",")+`]}`)
}

// WithBooks has a book being read, one to read and one just added, in two libraries, and BookOrbit set up.
func WithBooks(t *testing.T) (*Test, *BookOrbit) {
	b := &BookOrbit{
		Active: []string{
			`{"id":12,"libraryId":2,"title":"A Plan","authors":["Ann Author"],"readingProgress":null,"readStatus":{"status":"want_to_read"},"addedAt":"2026-01-30T10:00:00Z","hasCover":false}`,
			`{"id":11,"libraryId":1,"title":"A Tale","authors":["Ann Author","Ben Writer"],"readingProgress":0.42,"readStatus":{"status":"reading","updatedAt":"2026-01-31T10:00:00Z"},"addedAt":"2026-01-10T10:00:00Z","hasCover":true,"coverVersion":"a b"}`,
		},
		Recent:    []string{`{"id":13,"libraryId":1,"title":"A Novelty","authors":[],"readingProgress":100,"readStatus":{"status":"read"},"addedAt":"2026-01-31T10:00:00Z","hasCover":true}`},
		Libraries: `[{"id":1,"name":"Fiction","displayOrder":0,"bookCount":2},{"id":2,"name":" Non-Fiction ","displayOrder":1,"bookCount":1}]`,
		Cover:     http.NotFound,
	}
	server := httptest.NewServer(b)
	t.Cleanup(server.Close)
	l := WithLists(t)
	l.Config.BookOrbit = config.BookOrbit{Key: BookKey, PublicURL: "https://books.example", URL: server.URL}
	l.Build()
	l.Books(false)
	return l, b
}

// Books reads BookOrbit.
func (t *Test) Books(wantError bool) {
	t.Helper()
	if err := t.App.BookOrbit.Update(t.Context()); (err != nil) != wantError {
		t.Fatalf("got %v", err)
	} else if err != nil && (strings.Contains(err.Error(), BookKey) || strings.Contains(integration.Explain(err), BookKey)) {
		t.Errorf("the key is in %v", err)
	}
}
