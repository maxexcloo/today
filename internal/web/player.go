package web

import (
	"database/sql"
	"net/http"
	"strconv"

	"github.com/maxexcloo/today/internal/integration"
)

const longestEpisode = 7 * 24 * 60 * 60 // In seconds, which no real position is past.

// position is how far the reader is in an episode, which may have changed since its page was opened.
func (s *server) position(r *http.Request) (any, error) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	i, err := s.store.Item(r.Context(), id)
	if err == nil && i.Source != "podcast" {
		err = sql.ErrNoRows
	}
	return map[string]int{"position": i.Position}, err
}

// setPosition keeps how far the reader is in an episode as the player goes, and that it was played at its end.
func (s *server) setPosition(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	position, err := strconv.ParseInt(r.FormValue("position"), 10, 64)
	ended := r.FormValue("ended")
	if err != nil || position < 0 || position > longestEpisode || ended != "" && ended != "1" {
		http.Error(w, "Bad request", http.StatusBadRequest)
		return
	}
	if err := s.store.SetPosition(r.Context(), id, position, ended == "1"); err != nil {
		fail(w, err)
		return
	}
	s.registry.SendNow(integration.PocketCasts)
	changed(w, r, id)
}
