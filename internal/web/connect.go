package web

import (
	"context"
	"net/http"
	"time"

	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
)

// pairPage shows how a sign-in with a code or password goes, on a page among those of what the service brings.
func (s *server) pairPage(m integration.Meta, pairer integration.Pairer) http.HandlerFunc {
	back, prompt := view{Source: m.Source}, pairer.Prompt()
	return func(w http.ResponseWriter, r *http.Request) {
		look, done := s.chooseLook(w, r, back, "thumbnails", "zoom")
		if done {
			return
		}
		places, err := s.places(r, back, m.Section, store.Midnight(time.Now()))
		if err != nil {
			fail(w, err)
			return
		}
		shown := pairer.Pairing()
		if connected := s.registry.Connected(r.Context(), m.ID); connected && shown.State == "" {
			shown.State = "connected"
		} else if !connected && shown.State == "connected" {
			shown.State = "" // It was refused since.
		}
		w.Header().Set("Cache-Control", "no-store")
		s.render(w, "connect.gohtml", map[string]any{
			"BackAddress": back.address(), "BackLabel": m.Label, "ConnectAddress": prompt.Address, "ConnectedLine": prompt.Soon,
			"Look": look, "Name": m.Name, "Pairing": shown, "Password": prompt.Password, "Places": places, "Title": "Connect " + m.Name + " · Today",
		})
	}
}

// connection is a service the page offers to connect.
type connection struct{ Address, Name, Use string }

// connect is the service the view's page is for, if it isn't connected. Queue's page of every service
// offers only YouTube, as its Queue button is on stories too.
func (s *server) connect(ctx context.Context, v view) connection {
	service := v.service()
	if v.Source == "podcast" || v.Source == "stremio" || v.Source == "youtube" {
		service = v.Source
	}
	connector, ok := integration.Find[integration.Connector](s.registry, service)
	if !ok || v.List != nil || s.registry.Connected(ctx, service) {
		return connection{}
	}
	prompt := connector.Prompt()
	return connection{prompt.Address, s.registry.Name(service), prompt.Use}
}
