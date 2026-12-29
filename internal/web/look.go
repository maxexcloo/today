package web

import (
	"maps"
	"net/http"
	"net/url"
	"slices"
)

// setting is something the reader can choose about how pages look, kept in a cookie and shown as a
// row of the View menu, or in the sidebar.
type setting struct {
	Name    string
	Values  []string
	Default string
	Each    bool // Whether each group of pages keeps its own.
	Side    bool // Whether the sidebar offers it.
}

var settings = []setting{
	{"view", []string{"cards", "list", "thumbnails"}, "cards", true, false},
	{"zoom", []string{"75", "100", "125", "150"}, "100", true, false},
	{"width", []string{"fixed", "full"}, "fixed", false, false},
	{"theme", []string{"automatic", "light", "dark"}, "automatic", false, false},
	{"colour", []string{"automatic", "red", "orange", "green", "blue", "purple"}, "automatic", false, false},
	{"follows", []string{"liked", "title"}, "liked", false, true}, // The order of subreddits, channels and shows.
}

// look is how a page is shown.
type look struct {
	Chosen map[string]string // The value of each setting.
	Rows   []row
	Side   row // The order of what is followed.

	episodes bool // Whether the page has only podcasts' episodes.
}

type row struct {
	setting
	Options    []option
	Less, More string // The addresses of the values beside the current one, or "" at either end.
}

// View is how the page's stories are laid out. A list of episodes isn't like Hacker News's, so it is episodes.
func (l look) View() string {
	if l.episodes && l.Chosen["view"] == "list" {
		return "episodes"
	}
	return l.Chosen["view"]
}

// Accent is the colour shown, which follows the view unless one is chosen.
func (l look) Accent() string {
	if chosen := l.Chosen["colour"]; chosen != "automatic" {
		return chosen
	}
	return l.Automatic()
}

// Automatic is the view's own colour.
func (l look) Automatic() string {
	if l.View() == "list" {
		return "orange"
	}
	return "red"
}

// chooseLook is how to show the view's page, as chosen on this device or else as its source's own
// site does, and the menu to change it. Without names the settings and values that would do nothing
// there. A choice in the address is remembered, then done is true as it goes back to the same page. It is
// also true once a failure was answered.
func (s *server) chooseLook(w http.ResponseWriter, r *http.Request, v view, without ...string) (l look, done bool) {
	preferences, err := s.store.Preferences(r.Context())
	if err != nil {
		fail(w, err)
		return l, true
	}
	l.Chosen, l.episodes = map[string]string{}, v.episodes()
	asked, query := r.URL.Query(), r.URL.Query()
	for _, s := range settings {
		query.Del(s.Name)
	}
	for _, s := range settings {
		l.Chosen[s.Name] = s.Default
		if slices.Contains(without, s.Name) {
			continue
		}
		s.Values = slices.DeleteFunc(slices.Clone(s.Values), func(value string) bool { return slices.Contains(without, value) })
		name := s.Name
		if s.Each {
			name += "-" + v.group()
		}
		if own := map[string]string{"view-book": "thumbnails", "view-hn": "list", "view-podcast": "list", "view-queue": "thumbnails", "view-stremio": "thumbnails", "view-youtube": "thumbnails"}[name]; slices.Contains(s.Values, own) {
			l.Chosen[s.Name] = own
		}
		if s.Side {
			l.Chosen[s.Name] = preferences.FollowsOrder
		}
		if cookie, err := r.Cookie(name); err == nil && slices.Contains(s.Values, cookie.Value) {
			l.Chosen[s.Name] = cookie.Value
		}
		if value := asked.Get(s.Name); slices.Contains(s.Values, value) {
			http.SetCookie(w, &http.Cookie{Name: name, Value: value, Path: "/", MaxAge: 365 * 24 * 60 * 60, HttpOnly: true, SameSite: http.SameSiteLaxMode})
			done = true
		}
		each := row{setting: s}
		for _, value := range s.Values {
			link := maps.Clone(query)
			link.Set(s.Name, value)
			each.Options = append(each.Options, option{value, "?" + link.Encode(), value == l.Chosen[s.Name]})
		}
		current := slices.Index(s.Values, l.Chosen[s.Name])
		if current > 0 {
			each.Less = each.Options[current-1].URL
		}
		if current < len(s.Values)-1 {
			each.More = each.Options[current+1].URL
		}
		if s.Side {
			l.Side = each
		} else {
			l.Rows = append(l.Rows, each)
		}
	}
	if done {
		http.Redirect(w, r, (&url.URL{Path: r.URL.Path, RawQuery: query.Encode()}).String(), http.StatusSeeOther)
	}
	return l, done
}

// chosen is a cookie's value, or "" without it.
func chosen(r *http.Request, name string) string {
	cookie, err := r.Cookie(name)
	if err != nil {
		return ""
	}
	return cookie.Value
}

// folded is whether part of the page was last left closed on this device.
func folded(r *http.Request, name string) bool { return chosen(r, name) == "folded" }
