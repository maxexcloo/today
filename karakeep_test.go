package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// testKarakeep holds bookmarks by ID, and answers as a proxy does while it is down.
type testKarakeep struct {
	bookmarks map[string]string
	down      bool
	broken    http.HandlerFunc    // Answers which lists hold a bookmark, instead of this.
	deleted   []string            // Lists, whose IDs aren't used again.
	empty     bool                // Whether it gives no bookmarks by mistake.
	lists     map[string][]string // The bookmarks in each.
	refuses   string              // A list that takes no more and can't be deleted.
	titles    []string            // Those sent with new bookmarks.
}

func (k *testKarakeep) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/v1/bookmarks/")
	list, inList := strings.CutPrefix(r.URL.Path, "/api/v1/lists")
	switch {
	case k.down:
		http.NotFound(w, r)
	case r.Header.Get("Authorization") != "Bearer key":
		w.WriteHeader(http.StatusUnauthorized)
	case id == "check-url":
		var held any
		for id, link := range k.bookmarks {
			if strings.TrimSuffix(link, "/") == strings.TrimSuffix(r.FormValue("url"), "/") {
				held = id
			}
		}
		json.NewEncoder(w).Encode(map[string]any{"bookmarkId": held})
	case r.URL.Path == "/api/v1/bookmarks" && r.Method == http.MethodGet:
		bookmarks := []any{}
		if !k.empty {
			for id, link := range k.bookmarks {
				bookmarks = append(bookmarks, map[string]any{"id": id, "title": id, "createdAt": time.Now(), "content": map[string]string{"type": "link", "url": link}})
			}
		}
		json.NewEncoder(w).Encode(map[string]any{"bookmarks": bookmarks, "nextCursor": nil})
	case r.Method == http.MethodGet && k.bookmarks[id] != "":
		json.NewEncoder(w).Encode(map[string]any{"id": id, "content": map[string]string{"type": "link", "url": k.bookmarks[id]}})
	case inList:
		k.serveList(w, r, strings.Split(list, "/"))
	case strings.HasSuffix(id, "/lists") && k.broken != nil:
		k.broken(w, r)
	case strings.HasSuffix(id, "/lists") && k.bookmarks[strings.TrimSuffix(id, "/lists")] != "":
		holding := []any{}
		for list, held := range k.lists {
			if slices.Contains(held, strings.TrimSuffix(id, "/lists")) {
				holding = append(holding, map[string]any{"id": list, "type": "manual"})
			}
		}
		json.NewEncoder(w).Encode(map[string]any{"lists": holding})
	case r.Method == http.MethodPost:
		var added struct{ Type, Title, URL string }
		json.NewDecoder(r.Body).Decode(&added)
		if added.Type != "link" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		k.bookmarks["new"], k.titles = added.URL, append(k.titles, added.Title)
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(map[string]any{"id": "new", "alreadyExists": false})
	case r.Method == http.MethodDelete && k.bookmarks[id] != "":
		delete(k.bookmarks, id)
		for list, held := range k.lists {
			k.lists[list] = slices.DeleteFunc(held, func(in string) bool { return in == id })
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		http.NotFound(w, r)
	}
}

func TestBookmarks(t *testing.T) {
	const link = "https://example.com/story?a=1&b=2"
	setup := func(t *testing.T) (*testKarakeep, *app, func(id, value string), func(wantError bool)) {
		store, err := openStore(filepath.Join(t.TempDir(), "today.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { store.db.Close() })
		// Two sources have the same link.
		if err := store.save(t.Context(), item{Source: "hn", ExternalID: "1", Title: "A story", URL: link, At: time.Now()},
			item{Source: "feed", ExternalID: "1", Title: "A story", URL: link, At: time.Now()}); err != nil {
			t.Fatal(err)
		}
		fake := &testKarakeep{bookmarks: map[string]string{}}
		server := httptest.NewServer(fake)
		t.Cleanup(server.Close)
		a := &app{karakeep: newKarakeep(server.Client(), "key", server.URL), store: store}
		handler := a.handler()
		press := func(id, value string) {
			t.Helper()
			request := httptest.NewRequest(http.MethodPost, "/item/"+id+"/bookmark", strings.NewReader(url.Values{"value": {value}}.Encode()))
			request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != http.StatusSeeOther {
				t.Fatalf("got %d", response.Code)
			}
		}
		sync := func(wantError bool) {
			t.Helper()
			if err := a.syncBookmarks(t.Context()); (err != nil) != wantError {
				t.Fatalf("got %v", err)
			}
		}
		return fake, a, press, sync
	}

	t.Run("added then deleted", func(t *testing.T) {
		fake, a, press, sync := setup(t)
		press("1", "1")
		sync(false)
		if items, err := a.bookmarked(t.Context()); err != nil || len(items) != 1 || fake.bookmarks["new"] != link {
			t.Errorf("got %v, %v and %v", items, err, fake.bookmarks)
		}
		press("1", "0")
		sync(false)
		if items, err := a.bookmarked(t.Context()); err != nil || len(items) != 0 || len(fake.bookmarks) != 0 {
			t.Errorf("got %v, %v and %v", items, err, fake.bookmarks)
		}
	})

	t.Run("already in Karakeep", func(t *testing.T) {
		fake, _, press, sync := setup(t)
		fake.bookmarks["old"] = link
		press("1", "1")
		sync(false)
		press("1", "0")
		sync(false)
		if len(fake.bookmarks) != 0 {
			t.Errorf("got %v", fake.bookmarks)
		}
	})

	t.Run("deleted in Karakeep", func(t *testing.T) {
		fake, _, press, sync := setup(t)
		press("1", "1")
		sync(false)
		clear(fake.bookmarks)
		press("1", "0")
		sync(false)
		press("1", "1")
		sync(false)
		if len(fake.bookmarks) != 1 {
			t.Errorf("got %v", fake.bookmarks)
		}
	})

	t.Run("shared by two items", func(t *testing.T) {
		fake, a, press, sync := setup(t)
		press("1", "1")
		sync(false)
		press("2", "1")
		sync(false)
		// As when the other loses its star in Miniflux.
		if err := a.store.exec(t.Context(), `UPDATE bookmarks SET wanted = 0 WHERE item_id = 1`); err != nil {
			t.Fatal(err)
		}
		sync(false)
		if len(fake.bookmarks) != 1 {
			t.Error("deleted while the other item needs it")
		}
		press("1", "0") // Bookmark is on for both, so this takes it off both.
		sync(false)
		if len(fake.bookmarks) != 0 {
			t.Errorf("got %v", fake.bookmarks)
		}
	})

	t.Run("Karakeep is down", func(t *testing.T) {
		fake, a, press, sync := setup(t)
		fake.down = true
		press("1", "1")
		sync(true)
		if items, _ := a.bookmarked(t.Context()); len(items) != 1 {
			t.Error("the choice was lost")
		}
		press("1", "0")
		sync(false) // Nothing was added.
		press("1", "1")
		sync(true)
		fake.down = false
		sync(false)
		if len(fake.bookmarks) != 1 {
			t.Fatalf("got %v", fake.bookmarks)
		}
		fake.down = true
		press("1", "0")
		sync(true)
		fake.down = false
		sync(false)
		if len(fake.bookmarks) != 0 {
			t.Errorf("got %v", fake.bookmarks)
		}
	})
}
