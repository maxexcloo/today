// Package integration is what every connected service has in common: how it is described, started, asked to
// sync and reported on. Each one is a package of its own under internal/integrations, and what only some can
// do is a small interface here, which the registry finds them by.
package integration

import (
	"cmp"
	"context"
	"fmt"
	"slices"
)

// The integrations' IDs. The first three are also the names their lists and follows are stored under, so
// they never change.
const (
	Karakeep    = "karakeep"
	PocketCasts = "podcast"
	YouTube     = "youtube"

	AI            = "ai"
	BookOrbit     = "book"
	HackerNews    = "hn"
	HomeAssistant = "homeassistant"
	Miniflux      = "miniflux"
	Reddit        = "reddit"
	Stremio       = "stremio"
)

// The names of AI's two jobs, whose statuses share its ID.
const (
	BriefingJob = "Briefing"
	RankingJob  = "Ranking"
)

// Meta describes an integration. It never changes while the app runs.
type Meta struct {
	ID          string
	Name        string   // The service's own name.
	Section     string   // The sidebar's section its items are in, or "" when it brings none.
	Source      string   // The source its items are stored under, or "".
	Label       string   // What its items are called in the sidebar.
	Follows     string   // What the reader follows there, in the plural, or "" when the sidebar lists none.
	Configured  bool     // Whether it is set up. One that isn't is never started.
	Connectable bool     // Whether the reader signs in from a page here.
	Env         []string // The names of the environment variables that set it up, or none when it needs none.
}

// Integration is a connected service.
type Integration interface {
	Meta() Meta
	// Start syncs in the background until the context ends. It returns at once.
	Start(ctx context.Context)
	Status() Status
	// SyncNow asks for everything to be read and sent soon. One already waiting covers it.
	SyncNow()
	// Connected is whether the service can be asked for the reader's own things now.
	Connected(ctx context.Context) bool
}

// Sender is an integration that is sent what the reader presses.
type Sender interface {
	// SendNow asks for the presses to be sent soon, without reading everything again.
	SendNow()
}

// Reporter is an integration whose syncs show in the footer, one status for each kind.
type Reporter interface{ Reports() []Status }

// Registry holds every integration, set up or not, in the sidebar's order. All are added before it is used.
type Registry struct{ all []Integration }

// Add registers integrations. Two with the same ID are a mistake in the program.
func (r *Registry) Add(integrations ...Integration) {
	for _, i := range integrations {
		id := i.Meta().ID
		if id == "" || r.get(id) != nil {
			panic(fmt.Sprintf("integration %q is unnamed or registered twice", id))
		}
		r.all = append(r.all, i)
	}
}

// All are the integrations in order.
func (r *Registry) All() []Integration { return slices.Clone(r.all) }

func (r *Registry) get(id string) Integration {
	for _, i := range r.all {
		if i.Meta().ID == id {
			return i
		}
	}
	return nil
}

// Start starts those that are set up.
func (r *Registry) Start(ctx context.Context) {
	for _, i := range r.all {
		if i.Meta().Configured {
			i.Start(ctx)
		}
	}
}

// Has is whether an integration is set up.
func (r *Registry) Has(id string) bool {
	i := r.get(id)
	return i != nil && i.Meta().Configured
}

// Connected is whether an integration is set up and signed in to.
func (r *Registry) Connected(ctx context.Context, id string) bool {
	return r.Has(id) && r.get(id).Connected(ctx)
}

// Name is the service's own name, or "" for an unknown ID.
func (r *Registry) Name(id string) string {
	if i := r.get(id); i != nil {
		return i.Meta().Name
	}
	return ""
}

// Section is the sidebar's section a source is in, or "" for one that has none, such as a saved link.
func (r *Registry) Section(source string) string {
	for _, i := range r.all {
		if m := i.Meta(); source != "" && m.Source == source {
			return m.Section
		}
	}
	return ""
}

// SyncNow asks those of the integrations that are set up to sync, or all of them without any IDs.
func (r *Registry) SyncNow(ids ...string) {
	for _, i := range r.all {
		if m := i.Meta(); m.Configured && (len(ids) == 0 || slices.Contains(ids, m.ID)) {
			i.SyncNow()
		}
	}
}

// SendNow asks those of the integrations that are set up to send what the reader pressed.
func (r *Registry) SendNow(ids ...string) {
	for _, id := range ids {
		if s, ok := Find[Sender](r, id); ok {
			s.SendNow()
		}
	}
}

// Reports are the statuses for the footer, by name, of what has run at least once.
func (r *Registry) Reports() []Status {
	var reports []Status
	for _, each := range Each[Reporter](r) {
		reports = append(reports, slices.DeleteFunc(each.Reports(), func(s Status) bool { return s.Next.IsZero() })...)
	}
	slices.SortFunc(reports, func(x, y Status) int { return cmp.Compare(x.Name, y.Name) })
	return reports
}

// Find is an integration as something only some can do. It is false when the integration can't or isn't set up.
func Find[T any](r *Registry, id string) (found T, ok bool) {
	if !r.Has(id) {
		return found, false
	}
	found, ok = r.get(id).(T)
	return found, ok
}

// Each are the integrations that are set up and can do something, in order.
func Each[T any](r *Registry) []T {
	var able []T
	for _, i := range r.all {
		if each, ok := i.(T); ok && i.Meta().Configured {
			able = append(able, each)
		}
	}
	return able
}
