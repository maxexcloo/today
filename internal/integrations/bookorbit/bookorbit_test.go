package bookorbit_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/integrations/bookorbit"
	"github.com/maxexcloo/today/internal/store"
)

func held(t *testing.T, l *apptest.Test, id string) store.Item {
	t.Helper()
	i, err := l.Store.ByID(t.Context(), "book", id)
	if err != nil {
		t.Fatal(err)
	}
	return i
}

// queued checks the titles in Queue, in order.
func queued(t *testing.T, l *apptest.Test, want ...string) {
	t.Helper()
	books, err := l.Store.Reading(t.Context())
	got := []string{}
	for _, i := range books {
		got = append(got, i.Title)
	}
	if err != nil || strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("got %q, %v, want %q", got, err, want)
	}
}

func TestBooksAreRead(t *testing.T) {
	l, b := apptest.WithBooks(t)
	want := []string{
		`{"filter":{"type":"group","join":"AND","rules":[{"type":"rule","field":"readStatus","operator":"includesAny","value":["reading","rereading","want_to_read"]}]},"sort":[{"field":"addedAt","dir":"desc"}],"pagination":{"page":0,"size":100}}`,
		`{"sort":[{"field":"addedAt","dir":"desc"}],"pagination":{"page":0,"size":50}}`,
	}
	if len(b.Asked) != len(want) {
		t.Fatalf("asked %q", b.Asked)
	}
	for n := range want {
		var got, wanted any
		if json.Unmarshal([]byte(b.Asked[n]), &got) != nil || json.Unmarshal([]byte(want[n]), &wanted) != nil || !reflect.DeepEqual(got, wanted) {
			t.Errorf("asked %s", b.Asked[n])
		}
	}
	i := held(t, l, "11")
	if i.Title != "A Tale" || i.Section != "Ann Author, Ben Writer" || i.URL != "https://books.example/book/11" || i.Picture != "/bookorbit/cover/11?v=a+b" ||
		i.BookStatus != "reading" || i.BookProgress != 42 || !i.At.Equal(time.Date(2026, 1, 10, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("got %+v", i)
	}
	if i := held(t, l, "12"); i.Picture != "" || i.BookProgress != 0 {
		t.Errorf("got %+v", i)
	}
	queued(t, l, "A Tale", "A Plan")
}

// inLibrary checks the titles of the books in a library.
func inLibrary(t *testing.T, l *apptest.Test, id string, want ...string) {
	t.Helper()
	books, err := l.Store.Books(t.Context(), id)
	got := []string{}
	for _, i := range books {
		got = append(got, i.Title)
	}
	if err != nil || strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("library %s: got %q, %v, want %q", id, got, err, want)
	}
}

func TestLibrariesAreRead(t *testing.T) {
	const both = `[{1 Fiction} {2 Non-Fiction}]`
	for name, test := range map[string]struct {
		change func(*apptest.BookOrbit)
		failed bool
		want   string
	}{
		"both":     {func(*apptest.BookOrbit) {}, false, both},
		"down":     {func(b *apptest.BookOrbit) { b.Down = true }, true, both},
		"empty":    {func(b *apptest.BookOrbit) { b.Libraries = `[]` }, false, both},
		"null":     {func(b *apptest.BookOrbit) { b.Libraries = `null` }, true, both},
		"not JSON": {func(b *apptest.BookOrbit) { b.Libraries = apptest.BookKey }, true, both},
		"unreadable": {func(b *apptest.BookOrbit) {
			b.Libraries = `[{"id":0,"name":"None"},{"id":3,"name":" "},{"id":"hidden-bookorbit"}]`
		}, true, both},
		"partial":  {func(b *apptest.BookOrbit) { b.Libraries = `[{"id":1,"name":"Novels"},{"id":2,"name":null}]` }, false, `[{1 Novels} {2 Non-Fiction}]`},
		"one gone": {func(b *apptest.BookOrbit) { b.Libraries = `[{"id":2,"name":"Non-Fiction"}]` }, false, `[{2 Non-Fiction}]`},
		"no books": {func(b *apptest.BookOrbit) { b.Broken, b.Libraries = `{}`, `[{"id":4,"name":"Comics"}]` }, true, `[{4 Comics}]`},
	} {
		t.Run(name, func(t *testing.T) {
			l, b := apptest.WithBooks(t)
			test.change(b)
			l.Books(test.failed)
			if follows, err := l.Store.Follows(t.Context(), "book"); err != nil || fmt.Sprint(follows) != test.want {
				t.Errorf("got %v, %v, want %s", follows, err, test.want)
			}
			inLibrary(t, l, "1", "A Novelty", "A Tale")
			inLibrary(t, l, "2", "A Plan")
		})
	}
}

func TestBooksKeepTheirLibrary(t *testing.T) {
	l, b := apptest.WithBooks(t)
	b.Libraries = `{}` // Failing doesn't stop the books.
	b.Active = nil
	b.Recent = []string{`{"id":11,"title":"A Tale","addedAt":"2026-01-10T10:00:00Z"}`, `{"id":12,"libraryId":1,"title":"A Plan","addedAt":"2026-01-30T10:00:00Z"}`, `{"id":15,"libraryId":null,"title":"Loose"}`}
	l.Books(true)
	inLibrary(t, l, "1", "A Novelty", "A Plan", "A Tale")
	inLibrary(t, l, "2")
	inLibrary(t, l, "", "Loose", "A Novelty", "A Plan", "A Tale")
}

func TestLibrariesAreNotChannels(t *testing.T) {
	l, _ := apptest.WithBooks(t)
	if err := l.Store.Save(t.Context(), store.Item{Source: "youtube", ExternalID: "90", Title: "A clip", URL: store.VideoURL("clip"), Section: "Fiction", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := l.Store.MatchChannels(t.Context()); err != nil {
		t.Fatal(err)
	}
	if i, err := l.Store.ByID(t.Context(), "youtube", "90"); err != nil || i.Channel != "" {
		t.Errorf("got %+v, %v", i, err)
	}
}

func TestProgressIsAPercentage(t *testing.T) {
	number := func(n float64) *float64 { return &n }
	for _, test := range []struct {
		given *float64
		want  int
	}{{nil, 0}, {number(-5), 0}, {number(0), 0}, {number(0.004), 0}, {number(0.426), 43}, {number(1), 100}, {number(1.4), 1}, {number(42), 42}, {number(99.6), 100}, {number(250), 100}} {
		if got := bookorbit.Percent(test.given); got != test.want {
			t.Errorf("got %d, want %d", got, test.want)
		}
	}
}

func TestMissingFieldsAreAllowed(t *testing.T) {
	l, b := apptest.WithBooks(t)
	b.Recent = []string{
		`{"id":20}`,
		`{"id":21,"title":null,"authors":null,"readingProgress":null,"readStatus":null,"addedAt":null,"hasCover":null,"coverVersion":null}`,
		`{"id":11,"title":"","authors":[null," "],"readStatus":{"status":"reading"},"readingProgress":50}`,
	}
	l.Books(false)
	for _, id := range []string{"20", "21"} {
		if i := held(t, l, id); i.Title != "Untitled" || time.Since(i.At) > time.Minute || i.BookStatus != "" {
			t.Errorf("got %+v", i)
		}
	}
	// What is missing doesn't replace what is known.
	if i := held(t, l, "11"); i.Title != "A Tale" || i.Section != "Ann Author, Ben Writer" || i.At.Year() != 2026 || i.BookProgress != 50 {
		t.Errorf("got %+v", i)
	}
}

func TestErrorsAndEmptyAnswersClearNothing(t *testing.T) {
	for name, test := range map[string]struct {
		change func(*apptest.BookOrbit)
		failed bool
	}{
		"down":        {func(b *apptest.BookOrbit) { b.Down = true }, true},
		"empty":       {func(b *apptest.BookOrbit) { b.Active, b.Recent = nil, nil }, false},
		"none active": {func(b *apptest.BookOrbit) { b.Active = nil }, false},
		"not JSON":    {func(b *apptest.BookOrbit) { b.Broken = apptest.BookKey }, true},
		"no items":    {func(b *apptest.BookOrbit) { b.Broken = `{}` }, true},
		"unreadable":  {func(b *apptest.BookOrbit) { b.Broken = `{"items":[{"id":"hidden-bookorbit"}]}` }, true},
		"partial":     {func(b *apptest.BookOrbit) { b.Active[0] = `{"title":"Without an ID"}` }, false},
		"cut short":   {func(b *apptest.BookOrbit) { b.Broken = `{"items":[` + b.Active[0] + `],"total":2}` }, false},
	} {
		t.Run(name, func(t *testing.T) {
			l, b := apptest.WithBooks(t)
			test.change(b)
			l.Books(test.failed)
			queued(t, l, "A Tale", "A Plan")
			if i := held(t, l, "11"); i.BookProgress != 42 {
				t.Errorf("got %+v", i)
			}
		})
	}
}

func TestOneAnswerFailingKeepsTheOther(t *testing.T) {
	l, b := apptest.WithBooks(t)
	b.Broken = `{}`
	b.Recent = []string{`{"id":14,"title":"Newest","readStatus":{"status":"reading"},"addedAt":"2026-02-01T10:00:00Z"}`}
	l.Books(true)
	queued(t, l, "Newest", "A Tale", "A Plan")
}

func TestABookNoLongerReadLeavesQueue(t *testing.T) {
	l, b := apptest.WithBooks(t)
	b.Active = b.Active[:1]
	l.Books(false)
	queued(t, l, "A Plan")
	if i := held(t, l, "11"); i.BookStatus != "" || i.BookProgress != 0 {
		t.Errorf("got %+v", i)
	}
	if i := held(t, l, "13"); i.BookStatus != "read" {
		t.Errorf("got %+v", i)
	}
}

func TestEveryPageOfActiveBooksIsRead(t *testing.T) {
	l, b := apptest.WithBooks(t)
	b.Active = nil
	for n := range 201 {
		b.Active = append(b.Active, fmt.Sprintf(`{"id":%d,"title":"Book %d","readStatus":{"status":"rereading"}}`, 1000+n, n))
	}
	b.Asked = nil
	l.Books(false)
	if books, err := l.Store.Reading(t.Context()); err != nil || len(books) != 201 || len(b.Asked) != 4 {
		t.Errorf("got %d books, %v, from %d queries", len(books), err, len(b.Asked))
	}
}

func TestReadingAgainKeepsWhatWasPressed(t *testing.T) {
	l, _ := apptest.WithBooks(t)
	id := apptest.Itoa(held(t, l, "11").ID)
	l.Presses("/item/"+id+"/rating", url.Values{"value": {"1"}})
	l.Presses("/item/"+id+"/read", nil)
	l.Do(`UPDATE items SET watch = 'watched' WHERE id = ` + id)
	l.Books(false)
	if i := held(t, l, "11"); i.Rating != 1 || !i.Read || i.Watch != "watched" || apptest.Itoa(i.ID) != id {
		t.Errorf("got %+v", i)
	}
	// The model is told of no book.
	for _, signal := range []store.Signal{store.Liked, store.Opened} {
		if items, err := l.Store.Signalled(t.Context(), signal); err != nil || len(items) != 0 {
			t.Errorf("%s: got %+v, %v", signal, items, err)
		}
	}
	items, err := l.Store.Unscored(t.Context(), time.Time{})
	for _, i := range items {
		if i.Source == "book" {
			t.Errorf("%s is to be scored, %v", i.Title, err)
		}
	}
}

func TestCovers(t *testing.T) {
	l, b := apptest.WithBooks(t)
	elsewhere := 0
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { elsewhere++ }))
	defer other.Close()
	send := func(kind, body string, code int) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", kind)
			w.Header().Set("Set-Cookie", "session="+apptest.BookKey)
			w.Header().Set("X-Key", apptest.BookKey)
			w.WriteHeader(code)
			io.WriteString(w, body)
		}
	}
	for name, test := range map[string]struct {
		id    string
		cover http.HandlerFunc
		code  int
	}{
		"a cover":    {"11?v=2", send("image/webp", "picture", http.StatusOK), http.StatusOK},
		"none":       {"11", send("text/plain", apptest.BookKey, http.StatusNotFound), http.StatusNotFound},
		"refused":    {"11", send("image/png", apptest.BookKey, http.StatusUnauthorized), http.StatusBadGateway},
		"a page":     {"11", send("text/html", apptest.BookKey, http.StatusOK), http.StatusBadGateway},
		"scriptable": {"11", send("image/svg+xml", "<svg/>", http.StatusOK), http.StatusBadGateway},
		"redirected": {"11", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, other.URL, http.StatusFound) }, http.StatusBadGateway},
		"huge": {"11", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "image/png")
			w.Header().Set("Content-Length", fmt.Sprint(bookorbit.MaxCover+1))
		}, http.StatusBadGateway},
		"a name":      {"abc", nil, http.StatusNotFound},
		"signed":      {"-1", nil, http.StatusNotFound},
		"a way out":   {"..%2F..%2Fusers", nil, http.StatusNotFound},
		"with a tail": {"11%2Fdownload", nil, http.StatusNotFound},
		"with query":  {"11%3Fsize=1", nil, http.StatusNotFound},
		"too long":    {strings.Repeat("1", 20), nil, http.StatusNotFound},
	} {
		b.Cover, b.Asked = test.cover, nil
		response := httptest.NewRecorder()
		l.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/bookorbit/cover/"+test.id, nil))
		header, body := response.Header(), response.Body.String()
		if response.Code != test.code || header.Get("X-Content-Type-Options") != "nosniff" || strings.Contains(fmt.Sprint(header, body), apptest.BookKey) {
			t.Errorf("%s: got %d with %v and %q", name, response.Code, header, body)
		}
		if test.code == http.StatusOK && (body != "picture" || header.Get("Content-Type") != "image/webp" || header.Get("Cache-Control") != "private, max-age=3600") {
			t.Errorf("%s: got %v and %q", name, header, body)
		}
		if test.code != http.StatusOK && header.Get("Cache-Control") != "" {
			t.Errorf("%s: a failure is cached", name)
		}
		if want := test.cover != nil; (len(b.Asked) == 1) != want || want && b.Asked[0] != "/api/v1/books/11/thumbnail" {
			t.Errorf("%s: asked for %q", name, b.Asked)
		}
	}
	if elsewhere != 0 {
		t.Error("a redirect was followed")
	}
}

func TestCoverWithoutEndIsCutOff(t *testing.T) {
	l, b := apptest.WithBooks(t)
	b.Cover = func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		part := make([]byte, 1<<20)
		for range bookorbit.MaxCover>>20 + 1 {
			w.Write(part)
		}
	}
	server := httptest.NewServer(l.Handler())
	defer server.Close()
	res, err := http.Get(server.URL + "/bookorbit/cover/11")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if _, err := io.Copy(io.Discard, res.Body); err == nil {
		t.Error("it looks whole")
	}
}
