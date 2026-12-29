package web

import (
	"context"
	"slices"
	"strconv"
	"time"

	"github.com/maxexcloo/today/internal/store"
)

// How many of each group Stremio's own page opens with. Thumbnails are in a row that scrolls sideways, and the rest
// are one under another.
const (
	rowOfTiles = 12
	rowOfLines = 5
)

// tvGroups are Stremio's groups, in the order of its page and sidebar.
var tvGroups = []struct{ label, name string }{
	{"Continue Watching", store.StremioContinue}, {"New Episodes", store.StremioNew}, {"Upcoming", store.StremioUpcoming}, {"Shows", store.StremioShows}, {"Films", store.StremioFilms},
}

// tvLabel is a group's, or "" when there is none by that name.
func tvLabel(name string) string {
	for _, g := range tvGroups {
		if g.name == name {
			return g.label
		}
	}
	return ""
}

// tvPlaces are links to the groups with something in them, and to the one shown.
func (s *server) tvPlaces(ctx context.Context, v view) ([]place, error) {
	counts, err := s.store.StremioCounts(ctx)
	if err != nil {
		return nil, err
	}
	var places []place
	for _, g := range tvGroups {
		current := v.Source == "stremio" && v.Sub == g.name
		if counts[g.name] > 0 || current {
			places = append(places, place{option: option{g.label, v.With("stremio", g.name), current}, Count: counts[g.name]})
		}
	}
	return places, nil
}

// tv is Stremio's page, with the first of each group, or all of the group shown. It also gives whether there is
// anything, and anything the filter keeps, before what was read or watched was hidden.
func (s *server) tv(ctx context.Context, v view, tiles bool) (groups []group, held, matched bool, err error) {
	most := rowOfLines
	if tiles {
		most = rowOfTiles
	}
	shown := map[int64]bool{}
	for _, g := range tvGroups {
		if v.Sub != "" && v.Sub != g.name {
			continue
		}
		items, err := s.store.StremioGroup(ctx, g.name)
		if err != nil {
			return nil, false, false, err
		}
		held = held || len(items) > 0
		if v.Sub == "" && g.name == store.StremioUpcoming { // Each show once, with its next episode.
			next := map[string]bool{}
			items = slices.DeleteFunc(items, func(i store.Item) bool {
				again := next[i.Show]
				next[i.Show] = true
				return again
			})
		}
		if items, err = s.progressed(ctx, v, items); err != nil {
			return nil, false, false, err
		}
		matched = matched || len(items) > 0
		if g.name != store.StremioContinue { // Opening what is in progress doesn't finish it.
			items = v.hide(items)
		}
		switch {
		case v.Sub == "":
			row := group{day: g.label, URL: v.With("stremio", g.name), Row: tiles, Cards: cards(items[:min(most, len(items))], 1)}
			for n := range row.Cards {
				c := &row.Cards[n]
				c.Again = c.ID != 0 && shown[c.ID]
				shown[c.ID] = true
			}
			groups = append(groups, row)
		case !tiles && (g.name == store.StremioNew || g.name == store.StremioUpcoming): // Thumbnails say when, so days share a row.
			groups = append(groups, v.days(items)...)
		default:
			groups = append(groups, group{Cards: cards(v.order(items), 1)})
		}
	}
	return groups, held, matched, nil
}

// days are items in order, under the day of each.
func (v view) days(items []store.Item) (groups []group) {
	for len(items) > 0 {
		day := store.Midnight(items[0].At)
		n := slices.IndexFunc(items, func(i store.Item) bool { return !store.Midnight(i.At).Equal(day) })
		if n < 0 {
			n = len(items)
		}
		heading := v.heading(day)
		if day.After(time.Now()) && day.Year() != time.Now().Year() {
			heading += " " + strconv.Itoa(day.Year())
		}
		groups = append(groups, group{day: heading, Cards: cards(items[:n], 1)})
		items = items[n:]
	}
	return groups
}

// Upcoming is whether it isn't out yet, and so isn't an item with buttons.
func (i story) Upcoming() bool { return i.ID == 0 && i.Source == "stremio" }

// day is a short date to come, with its year when that isn't this one.
func day(t time.Time) string {
	if t.Year() != time.Now().Year() {
		return t.Format("Mon, 2 Jan 2006")
	}
	return t.Format("Mon, 2 Jan")
}

// emptyTV is what Stremio's page or a group of it says without anything in it.
func emptyTV(name string) empty {
	switch name {
	case store.StremioContinue:
		return empty{Title: "Nothing in Progress", Line: "Shows and films you start in Stremio show here until you finish them."}
	case store.StremioNew:
		return empty{Title: "No New Episodes", Line: "New episodes of the shows in your Stremio library show here for 30 days."}
	case store.StremioUpcoming:
		return empty{Title: "Nothing Upcoming", Line: "Episodes and films from your Stremio library with a date ahead show here."}
	case store.StremioShows:
		return empty{Title: "No Shows Yet", Line: "Shows you add to your library in Stremio show here."}
	case store.StremioFilms:
		return empty{Title: "No Films Yet", Line: "Films you add to your library in Stremio show here."}
	}
	return empty{Title: "Nothing from Stremio Yet", Line: "What you are watching, new episodes and your library in Stremio show here."}
}
