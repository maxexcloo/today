package apptest

import (
	"cmp"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"
)

// Karakeep holds bookmarks by ID, and answers as a proxy does while it is down.
type Karakeep struct {
	Bookmarks map[string]string
	Down      bool
	Broken    http.HandlerFunc    // Answers which lists hold a bookmark, instead of this.
	Deleted   []string            // Lists, whose IDs aren't used again.
	Empty     bool                // Whether it gives no bookmarks by mistake.
	Lists     map[string][]string // The bookmarks in each.
	Named     map[string]string   // The titles of bookmarks, by ID. Others have their ID.
	Refuses   string              // A list that takes no more and can't be deleted.
	Titles    []string            // Those sent with new bookmarks.
	Unread    string              // A list whose bookmarks it fails to give.

	Asked   []string  // The method and path of each request to Tabs.
	Partial bool      // Whether its second page of bookmarks fails.
	Tabs    *Karakeep // The reader's second account there, whose key is "tabs", or nil.
}

// ServeHTTP answers as Karakeep does.
func (k *Karakeep) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if k.Tabs != nil && r.Header.Get("Authorization") == "Bearer tabs" {
		k.Tabs.Asked = append(k.Tabs.Asked, r.Method+" "+r.URL.Path)
		r.Header.Set("Authorization", "Bearer key")
		k.Tabs.ServeHTTP(w, r)
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/api/v1/bookmarks/")
	list, inList := strings.CutPrefix(r.URL.Path, "/api/v1/lists")
	switch {
	case k.Down:
		http.NotFound(w, r)
	case r.Header.Get("Authorization") != "Bearer key":
		w.WriteHeader(http.StatusUnauthorized)
	case id == "check-url":
		var held any
		for id, link := range k.Bookmarks {
			if strings.TrimSuffix(link, "/") == strings.TrimSuffix(r.FormValue("url"), "/") {
				held = id
			}
		}
		json.NewEncoder(w).Encode(map[string]any{"bookmarkId": held})
	case r.FormValue("cursor") != "":
		w.WriteHeader(http.StatusBadGateway)
	case r.URL.Path == "/api/v1/bookmarks" && r.Method == http.MethodGet:
		bookmarks, next := []any{}, any(nil)
		if k.Partial {
			next = "more"
		}
		if !k.Empty {
			for id, link := range k.Bookmarks {
				bookmarks = append(bookmarks, map[string]any{"id": id, "title": cmp.Or(k.Named[id], id), "createdAt": time.Now(), "content": map[string]string{"type": "link", "url": link}})
			}
		}
		json.NewEncoder(w).Encode(map[string]any{"bookmarks": bookmarks, "nextCursor": next})
	case r.Method == http.MethodGet && k.Bookmarks[id] != "":
		json.NewEncoder(w).Encode(map[string]any{"id": id, "content": map[string]string{"type": "link", "url": k.Bookmarks[id]}})
	case inList:
		k.serveList(w, r, strings.Split(list, "/"))
	case strings.HasSuffix(id, "/lists") && k.Broken != nil:
		k.Broken(w, r)
	case strings.HasSuffix(id, "/lists") && k.Bookmarks[strings.TrimSuffix(id, "/lists")] != "":
		holding := []any{}
		for list, held := range k.Lists {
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
		k.Bookmarks["new"], k.Titles = added.URL, append(k.Titles, added.Title)
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(map[string]any{"id": "new", "alreadyExists": false})
	case r.Method == http.MethodDelete && k.Bookmarks[id] != "":
		delete(k.Bookmarks, id)
		for list, held := range k.Lists {
			k.Lists[list] = slices.DeleteFunc(held, func(in string) bool { return in == id })
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		http.NotFound(w, r)
	}
}

// serveList answers for the lists, of which "smart" is a smart list and "shared" one the reader
// can only view.
func (k *Karakeep) serveList(w http.ResponseWriter, r *http.Request, path []string) {
	switch {
	case len(path) == 1 && r.Method == http.MethodPost:
		var added struct{ Name, Icon string }
		json.NewDecoder(r.Body).Decode(&added)
		if added.Icon == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if slices.Contains(k.Deleted, added.Name) {
			added.Name += " again"
		}
		k.Lists[added.Name] = nil
		json.NewEncoder(w).Encode(map[string]string{"id": added.Name})
	case len(path) == 1:
		var lists []any
		for id := range k.Lists {
			l := map[string]any{"id": id, "name": id, "parentId": nil, "type": "manual", "userRole": "owner"}
			switch id {
			case "smart":
				l["type"] = "smart"
			case "shared":
				l["userRole"] = "viewer"
			case "nested":
				if _, kept := k.Lists["mine"]; kept {
					l["parentId"] = "mine"
				}
			case "deeper":
				l["parentId"] = "nested"
			}
			lists = append(lists, l)
		}
		json.NewEncoder(w).Encode(map[string]any{"lists": lists})
	case len(path) == 2 && r.Method == http.MethodDelete && path[1] != k.Refuses:
		if _, held := k.Lists[path[1]]; !held {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		delete(k.Lists, path[1])
		k.Deleted = append(k.Deleted, path[1])
		w.WriteHeader(http.StatusNoContent)
	case len(path) == 3 && path[1] == k.Unread:
		w.WriteHeader(http.StatusBadGateway)
	case len(path) == 3:
		var bookmarks []any
		for _, id := range k.Lists[path[1]] {
			bookmarks = append(bookmarks, map[string]any{"id": id, "title": cmp.Or(k.Named[id], id), "createdAt": time.Now(), "content": map[string]string{"type": "link", "url": k.Bookmarks[id]}})
		}
		json.NewEncoder(w).Encode(map[string]any{"bookmarks": bookmarks, "nextCursor": nil})
	case r.Method == http.MethodPut && path[1] != k.Refuses && path[1] != "smart" && path[1] != "shared":
		if !slices.Contains(k.Lists[path[1]], path[3]) {
			k.Lists[path[1]] = append(k.Lists[path[1]], path[3])
		}
		w.WriteHeader(http.StatusNoContent)
	case len(path) == 4 && r.Method == http.MethodDelete && slices.Contains(k.Lists[path[1]], path[3]):
		k.Lists[path[1]] = slices.DeleteFunc(k.Lists[path[1]], func(id string) bool { return id == path[3] })
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusBadRequest)
	}
}
