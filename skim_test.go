package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSkippingIsNotOpening(t *testing.T) {
	store, err := openStore(filepath.Join(t.TempDir(), "today.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.db.Close()
	type update struct {
		EntryIDs []int64 `json:"entry_ids"`
		Status   string
	}
	updates := make(chan update, 10)
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		var u update
		json.NewDecoder(r.Body).Decode(&u)
		slices.Sort(u.EntryIDs)
		updates <- u
	}))
	defer server.Close()
	expect := func(status string, ids ...int64) {
		t.Helper()
		select {
		case got := <-updates:
			if got.Status != status || !slices.Equal(got.EntryIDs, ids) {
				t.Errorf("told Miniflux %+v", got)
			}
		case <-time.After(5 * time.Second):
			t.Error("Miniflux wasn't told")
		}
	}
	posts := []item{}
	for n := range 5 {
		posts = append(posts, item{Source: "feed", ExternalID: fmt.Sprint(101 + n), Title: "An entry", At: time.Now()})
	}
	if err := store.save(t.Context(), posts...); err != nil {
		t.Fatal(err)
	}
	a := &app{miniflux: &miniflux{client: server.Client(), url: server.URL}, store: store}
	handler := a.handler()
	send := func(path string, values url.Values, script bool) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(values.Encode()))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		request.Header.Set("Referer", "http://example.com/?source=feed&skipped=1")
		if script {
			request.Header.Set("Sec-Fetch-Dest", "empty")
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response
	}
	check := func(where string, want ...int64) {
		t.Helper()
		items, err := store.items(t.Context(), where)
		if err != nil {
			t.Fatal(err)
		}
		var ids []int64
		for _, i := range items {
			ids = append(ids, i.ID)
		}
		slices.Sort(ids)
		if !slices.Equal(ids, want) {
			t.Errorf("%s: got %v, want %v", where, ids, want)
		}
	}

	send("/item/2/read", nil, true)
	expect("read", 102)

	// The page showed the newest first. Item 2 was opened before, so isn't part of the batch.
	batch := send("/skip", url.Values{"ids": {"4,3,2,1"}, "to": {"2"}}, true).Body.String()
	expect("read", 103, 104)
	check("read = 1", 2, 3, 4)
	check(isOpened, 2)

	send("/item/3/read", nil, true)
	expect("read", 103)
	if err := store.save(t.Context(), posts...); err != nil {
		t.Fatal(err)
	}
	check("read = 1", 2, 3, 4)
	check(isOpened, 2, 3)

	send("/unskip", url.Values{"batch": {batch}}, true)
	expect("unread", 104)
	check("read = 1", 2, 3)

	// Without the script, the page it goes back to offers to undo it.
	back := send("/skip", url.Values{"ids": {"5,4"}, "to": {"4"}}, false).Header().Get("Location")
	expect("read", 104, 105)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, back, nil))
	if !strings.HasPrefix(back, "/?skipped=") || !strings.HasSuffix(back, "&source=feed#4") || !strings.Contains(response.Body.String(), "2 Stories Marked as Read") {
		t.Errorf("went to %q", back)
	}

	response = httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/search?q=entry", nil))
	if !strings.Contains(response.Body.String(), `name="ids" value="5,4,3,2,1"`) {
		t.Error("search can't mark what it shows as read")
	}

	if code := send("/skip", url.Values{"ids": {"1"}, "to": {"9"}}, true).Code; code != http.StatusBadRequest {
		t.Errorf("got %d for a story that wasn't shown", code)
	}
	check("read = 0", 1)
}
