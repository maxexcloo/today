// Package integrations wires every integration there is into one registry. A new one is added here and
// nowhere else.
package integrations

import (
	"net/http"

	"github.com/maxexcloo/today/internal/config"
	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/integrations/ai"
	"github.com/maxexcloo/today/internal/integrations/bookorbit"
	"github.com/maxexcloo/today/internal/integrations/hn"
	"github.com/maxexcloo/today/internal/integrations/homeassistant"
	"github.com/maxexcloo/today/internal/integrations/karakeep"
	"github.com/maxexcloo/today/internal/integrations/miniflux"
	"github.com/maxexcloo/today/internal/integrations/pocketcasts"
	"github.com/maxexcloo/today/internal/integrations/reddit"
	"github.com/maxexcloo/today/internal/integrations/stremio"
	"github.com/maxexcloo/today/internal/integrations/youtube"
	"github.com/maxexcloo/today/internal/store"
)

// All is every integration by its own type, for what only it does.
type All struct {
	Registry *integration.Registry

	AI            *ai.Service
	BookOrbit     *bookorbit.Service
	HackerNews    *hn.Service
	HomeAssistant *homeassistant.Service
	Karakeep      *karakeep.Service
	Miniflux      *miniflux.Service
	PocketCasts   *pocketcasts.Service
	Reddit        *reddit.Service
	Stremio       *stremio.Service
	YouTube       *youtube.Service
}

// New makes every integration, whether it is set up or not. Nothing runs until the registry is started. Those
// sent a key make their own client from the one given.
func New(conf config.Config, client *http.Client, st *store.Store) *All {
	r := &integration.Registry{}
	a := &All{
		Registry:      r,
		AI:            ai.New(conf.OpenAI, st, r.Section),
		BookOrbit:     bookorbit.New(conf.BookOrbit, client, st),
		HackerNews:    hn.New(client, st),
		HomeAssistant: homeassistant.New(conf.HomeAssistant, client, st),
		Karakeep:      karakeep.New(conf.Karakeep, conf.KarakeepTabs, client, st, func() { r.SendNow(integration.Miniflux) }),
		Miniflux:      miniflux.New(conf.Miniflux, client, st, func() { r.SendNow(integration.Karakeep, integration.YouTube) }),
		PocketCasts:   pocketcasts.New(client, st),
		Reddit:        reddit.New(conf.Redlib, client, st),
		Stremio:       stremio.New(client, st),
	}
	var feeds youtube.Feeds // Left nil without Miniflux, as subscriptions then have nowhere to go.
	if conf.Miniflux.URL != "" {
		feeds = a.Miniflux
	}
	a.YouTube = youtube.New(conf.Google, conf.PublicURL, client, st, feeds)
	a.YouTube.OnMoved(func() { r.SendNow(integration.Miniflux) })

	// This is the sidebar's order: from A to Z by section, then by label.
	r.Add(a.BookOrbit, a.PocketCasts, a.Stremio, a.YouTube, a.Miniflux, a.HackerNews, a.Reddit, a.Karakeep, a.AI, a.HomeAssistant)
	return a
}
