package apptest

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/maxexcloo/today/internal/integration"
)

// YouTube holds one playlist's entries, by their IDs, and the changes asked of it.
type YouTube struct {
	Holders map[string]string // The playlist of each entry, or nil when they are in every playlist.
	Others  []string          // More playlists.
	Changes []string
	Down    bool
	Refuses map[string]string // The reasons for not adding videos.
	Full    bool
	Spent   bool
	Empty   bool // Whether it gives no entries or ratings by mistake.
	Entries map[string]string
	Likes   []string          // The playlist of liked videos.
	Ratings map[string]string // By video.
	Added   func()            // Runs before an addition is answered.
}

// ServeHTTP answers as YouTube does.
func (y *YouTube) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		y.Changes = append(y.Changes, r.Method+" "+r.URL.Path)
	}
	items := []any{}
	within := func(id, playlist string) bool { return y.Holders == nil || playlist == "" || y.Holders[id] == playlist }
	switch {
	case y.Down:
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	case y.Spent:
		refuse(w, http.StatusForbidden, "quotaExceeded")
		return
	case r.URL.Path == "/channels":
		items = append(items, integration.Object{"contentDetails": integration.Object{"relatedPlaylists": integration.Object{"likes": "likes"}}})
	case r.URL.Path == "/videos/rate":
		y.Ratings[r.FormValue("id")] = r.FormValue("rating")
		return
	case y.Empty && r.URL.Path != "/playlists":
	case r.URL.Path == "/videos/getRating":
		for _, id := range strings.Split(r.FormValue("id"), ",") {
			items = append(items, integration.Object{"videoId": id, "rating": cmp.Or(y.Ratings[id], "none")})
		}
	case r.FormValue("playlistId") == "likes":
		for _, id := range y.Likes {
			items = append(items, integration.Object{"id": id, "contentDetails": integration.Object{"videoId": id}})
		}
	case r.Method == http.MethodPost:
		var added struct {
			Snippet struct {
				PlaylistID string
				ResourceID struct{ VideoID string }
			}
		}
		json.NewDecoder(r.Body).Decode(&added)
		if why := y.Refuses[added.Snippet.ResourceID.VideoID]; why != "" {
			refuse(w, http.StatusNotFound, why)
			return
		}
		if y.Full {
			refuse(w, http.StatusForbidden, "playlistContainsMaximumNumberOfVideos")
			return
		}
		id := fmt.Sprint("entry", len(y.Changes))
		y.Entries[id] = added.Snippet.ResourceID.VideoID
		if y.Holders != nil {
			y.Holders[id] = added.Snippet.PlaylistID
		}
		if y.Added != nil {
			y.Added()
		}
		json.NewEncoder(w).Encode(map[string]string{"id": id})
		return
	case r.Method == http.MethodDelete && r.URL.Path == "/playlists":
		y.Others = slices.DeleteFunc(y.Others, func(id string) bool { return id == r.FormValue("id") })
		w.WriteHeader(http.StatusNoContent)
		return
	case r.Method == http.MethodDelete:
		if y.Entries[r.FormValue("id")] == "" {
			w.WriteHeader(http.StatusNotFound)
		}
		delete(y.Entries, r.FormValue("id"))
		return
	case r.URL.Path == "/playlists":
		for _, id := range append([]string{"behind-queue", "mine"}, y.Others...) {
			size := 0
			for entry := range y.Entries {
				if within(entry, id) {
					size++
				}
			}
			items = append(items, map[string]any{"id": id, "snippet": map[string]string{"title": id}, "contentDetails": map[string]int{"itemCount": size}})
		}
	default:
		for id, video := range y.Entries {
			if want := r.FormValue("videoId"); within(id, r.FormValue("playlistId")) && (want == "" || want == video) && (r.FormValue("id") == "" || slices.Contains(strings.Split(r.FormValue("id"), ","), id)) {
				items = append(items, map[string]any{"id": id, "snippet": map[string]string{"title": video, "videoOwnerChannelTitle": "A channel"}, "contentDetails": map[string]string{"videoId": video}})
			}
		}
	}
	json.NewEncoder(w).Encode(map[string]any{"items": items})
}

// refuse answers as YouTube does, with the reason beyond what errors show.
func refuse(w http.ResponseWriter, code int, why string) {
	w.WriteHeader(code)
	message := strings.Repeat("Long. ", 60)
	json.NewEncoder(w).Encode(integration.Object{"error": integration.Object{"code": code, "message": message, "errors": []integration.Object{{"message": message, "reason": why}}}})
}
