package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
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
		updates <- u
	}))
	defer server.Close()
	expect := func(status string, id int64) {
		t.Helper()
		select {
		case got := <-updates:
			if got.Status != status || !slices.Equal(got.EntryIDs, []int64{id}) {
				t.Errorf("told Miniflux %+v", got)
			}
		case <-time.After(5 * time.Second):
			t.Error("Miniflux wasn't told")
		}
	}
	posts := []item{}
	for n := range 3 {
		posts = append(posts, item{Source: "feed", ExternalID: fmt.Sprint(101 + n), Title: "An entry", At: time.Now()})
	}
	if err := store.save(t.Context(), posts...); err != nil {
		t.Fatal(err)
	}
	a := &app{miniflux: &miniflux{client: server.Client(), url: server.URL}, store: store}
	handler := a.handler()
	send := func(path string) {
		t.Helper()
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, path, nil))
		if response.Code != http.StatusSeeOther {
			t.Errorf("%s: got %d", path, response.Code)
		}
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

	send("/item/2/read")
	expect("read", 102)

	send("/item/3/skip")
	expect("read", 103)
	check("read = 1", 2, 3)
	check(isOpened, 2)

	send("/item/3/unskip")
	expect("unread", 103)
	check("read = 1", 2)

	// Opening a story after skipping it counts, and leaves nothing to undo.
	send("/item/3/skip")
	expect("read", 103)
	send("/item/3/read")
	expect("read", 103)
	if err := store.save(t.Context(), posts...); err != nil {
		t.Fatal(err)
	}
	check(isOpened, 2, 3)
	send("/item/3/unskip")
	expect("read", 103)
	check("read = 1", 2, 3)
}
