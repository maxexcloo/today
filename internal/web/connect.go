package web

import (
	"context"
	"database/sql"
	"net/http"
	"time"

	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
)

// pairPage shows a sign-in's code, and how it went.
func (s *server) pairPage(w http.ResponseWriter, r *http.Request) {
	look, done := s.chooseLook(w, r, view{Source: "podcast"}, "thumbnails", "zoom")
	if done {
		return
	}
	places, err := s.places(r, view{Source: "podcast"}, "Media", store.Midnight(time.Now()))
	if err != nil {
		fail(w, err)
		return
	}
	pairer, ok := integration.Find[integration.Pairer](s.registry, integration.PocketCasts)
	if !ok {
		fail(w, sql.ErrNoRows)
		return
	}
	shown := pairer.Pairing()
	if connected := s.registry.Connected(r.Context(), integration.PocketCasts); connected && shown.State == "" {
		shown.State = "connected"
	} else if !connected && shown.State == "connected" {
		shown.State = "" // It was refused since.
	}
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, "connect.gohtml", map[string]any{"Look": look, "Pairing": shown, "Places": places, "Title": "Connect Pocket Casts · Today"})
}

// connection is a service the page offers to connect.
type connection struct{ Address, Name, Use string }

// connect is the service the view's page is for, if it isn't connected. Queue's page of every service
// offers only YouTube, as its Queue button is on stories too.
func (s *server) connect(ctx context.Context, v view) connection {
	service := v.service()
	if v.Source == "podcast" || v.Source == "youtube" {
		service = v.Source
	}
	connector, ok := integration.Find[integration.Connector](s.registry, service)
	if !ok || v.List != nil || s.registry.Connected(ctx, service) {
		return connection{}
	}
	prompt := connector.Prompt()
	return connection{prompt.Address, s.registry.Name(service), prompt.Use}
}
