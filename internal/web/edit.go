package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
)

// maxEdited is how many items can be changed at once. YouTube takes about as many additions in a day.
const maxEdited = 200

// errAsItWas is for an item that has nothing to change.
var errAsItWas = errors.New("nothing to change")

// deed is what is done to each of the items chosen.
type deed struct {
	did  string                                        // What it did, after how many.
	from string                                        // What it takes them out of, which is asked about first, or "".
	note string                                        // What else that does.
	do   func(ctx context.Context, i store.Item) error // As pressing the item's own button does.
}

// removals are what else taking items out of these, or out of a service's list, does.
var removals = map[string]string{
	"Queue":    "Episodes leave Up Next in Pocket Casts too.",
	"Saved":    "Links are deleted from Karakeep, and episodes lose their star in Pocket Casts.",
	"karakeep": "Links stay in Saved and Karakeep.",
	"youtube":  "Videos leave the playlist on YouTube too.",
}

// bulk is what the bar for several items has beyond the buttons on every page.
type bulk struct {
	Files, Moves, Picks []store.List // Those in Karakeep to add to, those to move to, and playlists to add to.
	From                int64        // The list shown, to move from.
	Out                 *store.List  // The same to take items out of, or nil when it can't be edited.
}

// Removal is what else taking items out of a place does.
func (bulk) Removal(from string) string { return removals[from] }

// Name is how a form names the card's item: by its ID, or by its source and address for a list's entry without one.
func (c card) Name() string {
	if c.ID == 0 {
		return c.Source + " " + c.URL
	}
	return itoa(c.ID)
}

// bulk is nil for a page without anything to choose.
func (v view) bulk(groups []group, lists []store.List, shown int64) *bulk {
	if !slices.ContainsFunc(groups, func(g group) bool { return slices.ContainsFunc(g.Cards, card.Known) }) {
		return nil
	}
	b := bulk{From: shown}
	if v.List != nil && v.List.Editable {
		b.Out = v.List
	}
	service := v.service()
	for _, l := range lists {
		if !l.Editable {
			continue
		}
		switch l.Service {
		case "karakeep":
			if service == "karakeep" {
				b.Files = append(b.Files, l)
			}
		case "youtube": // Saved and Search can have videos too.
			if service == "youtube" || v.Source == "saved" || v.Source == "search" || v.Source == "youtube" {
				b.Picks = append(b.Picks, l)
			}
		}
		if shown != store.NoList && l.Service == service && l.ID != shown {
			b.Moves = append(b.Moves, l)
		}
	}
	return &b
}

// deed is what a form for several items asks for, or sql.ErrNoRows.
func (s *server) deed(r *http.Request) (deed, error) {
	if to := r.FormValue("add"); to != "" {
		l, err := s.list(r.Context(), to)
		if err == nil && !l.Editable {
			err = sql.ErrNoRows
		}
		return deed{did: "Added to " + l.Name(), do: func(ctx context.Context, i store.Item) error {
			// Adding one that is there already could put it there twice.
			if placed, err := s.store.Placed(ctx, []string{i.URL}); err != nil || l.Service == i.Shelf() && placed[store.Filing{List: l.ID, URL: i.URL}] {
				return err
			}
			return s.fileIn(ctx, l, i, true)
		}}, err
	}
	if to := r.FormValue("to"); to != "" {
		l, err := s.list(r.Context(), to)
		from, wrong := strconv.ParseInt(r.FormValue("from"), 10, 64)
		if err == nil && (wrong != nil || !l.Editable) {
			err = sql.ErrNoRows
		}
		return deed{did: "Moved to " + l.Name(), do: func(ctx context.Context, i store.Item) error {
			moved, err := s.move(ctx, i, from, l)
			if err == nil && !moved {
				err = errAsItWas
			}
			return err
		}}, err
	}
	if out := r.FormValue("remove"); out != "" {
		l, err := s.list(r.Context(), out)
		if err == nil && !l.Editable {
			err = sql.ErrNoRows
		}
		return deed{did: "Removed From " + l.Name(), from: l.Name(), note: removals[l.Service], do: func(ctx context.Context, i store.Item) error {
			// One that only a list nested in it holds stays there.
			placed, err := s.store.Placed(ctx, []string{i.URL})
			if err != nil {
				return err
			}
			if !placed[store.Filing{List: l.ID, URL: i.URL}] {
				return errAsItWas
			}
			return s.fileIn(ctx, l, i, false)
		}}, err
	}
	deeds := map[string]deed{
		// Unlike pressing Like on one, this saves none of them.
		"like": {did: "Liked", do: func(ctx context.Context, i store.Item) error {
			if (story{i}).Kind() == "stremio" {
				return sql.ErrNoRows
			}
			return s.store.Rate(ctx, i.ID, 1)
		}},
		"read":   {did: "Marked as Read", do: func(ctx context.Context, i store.Item) error { return s.store.Skip(ctx, i.ID) }},
		"unread": {did: "Marked as Unread", do: func(ctx context.Context, i store.Item) error { return s.store.Unskip(ctx, i.ID) }},
		"unqueue": {did: "Removed From Queue", from: "Queue", note: removals["Queue"], do: func(ctx context.Context, i store.Item) error {
			if i.Watch != "later" {
				return errAsItWas
			}
			return s.store.Watch(ctx, i.ID, "")
		}},
		"unsave": {did: "Removed From Saved", from: "Saved", note: removals["Saved"], do: func(ctx context.Context, i store.Item) error {
			saved := i.Bookmarked != 0
			if i.Source != "podcast" {
				kept, err := s.store.Kept(ctx, i.URL)
				if err != nil {
					return err
				}
				_, saved = kept[i.URL]
			}
			if !saved {
				return errAsItWas
			}
			return s.keep(ctx, i, false)
		}},
	}
	d, ok := deeds[r.FormValue("do")]
	if !ok {
		return d, sql.ErrNoRows
	}
	return d, nil
}

// unchanged is an item that a form for several left as it was.
type unchanged struct{ Name, Title, Why string }

// edit does one thing to several items, each by itself, so that one that fails holds up no other. Services are sent
// them from their queues, as for a single press. The page's script gets how each went, and without it there is a page
// that says so, or that asks first before removing several.
func (s *server) edit(w http.ResponseWriter, r *http.Request) {
	if r.PostFormValue("do") == "" && !r.PostForm.Has("add") && !r.PostForm.Has("remove") && !r.PostForm.Has("to") {
		http.Redirect(w, r, cameFrom(r).String(), http.StatusSeeOther) // Enter was pressed on a box.
		return
	}
	d, err := s.deed(r)
	if err != nil {
		fail(w, err)
		return
	}
	var chosen []string
	for _, name := range r.Form["item"] { // A page can have an item twice.
		if !slices.Contains(chosen, name) {
			chosen = append(chosen, name)
		}
	}
	isScript := r.Header.Get("Accept") == "application/json"
	if len(chosen) == 0 || len(chosen) > maxEdited {
		said := "Nothing Was Chosen"
		if len(chosen) > 0 {
			said = "Choose Up to " + plural(maxEdited, "Item") + " at Once"
		}
		if isScript {
			http.Error(w, said, http.StatusBadRequest)
			return
		}
		s.showEdit(w, r, http.StatusBadRequest, map[string]any{"Said": said})
		return
	}
	if d.from != "" && len(chosen) > 1 && !isScript && r.FormValue("sure") == "" {
		s.showEdit(w, r, http.StatusOK, map[string]any{"Again": chosen, "Button": "Remove", "Note": d.note, "Said": "Remove " + plural(len(chosen), "Item") + " From " + d.from + "?"})
		return
	}

	// Leaving the page doesn't stop it halfway.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 30*time.Second)
	defer cancel()
	done, again, failed := []string{}, []string{}, []string{}
	var left []unchanged
	for _, name := range chosen {
		i, err := s.named(ctx, name)
		if err == nil {
			err = d.do(ctx, i)
		}
		if err == nil {
			done = append(done, name)
			continue
		}
		u := unchanged{Name: name, Title: story{i}.Headline()}
		if i.ID != 0 { // An entry is an item by now.
			u.Name = itoa(i.ID)
		}
		if errors.Is(err, errHeld) {
			u.Why = "A Karakeep list holds it."
		} else if !errors.Is(err, errAsItWas) && !errors.Is(err, sql.ErrNoRows) {
			log.Printf("Changing several: %v", err)
		}
		left, again, failed = append(left, u), append(again, u.Name), append(failed, name)
	}
	s.registry.SendNow(integration.Karakeep, integration.YouTube, integration.PocketCasts, integration.Miniflux)

	var parts []string
	if len(done) > 0 {
		parts = append(parts, thousands(len(done))+" "+d.did)
	}
	if len(left) > 0 {
		parts = append(parts, thousands(len(left))+" Didn't Change")
	}
	said := strings.Join(parts, ", ")
	if isScript {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		json.NewEncoder(w).Encode(map[string]any{"done": done, "left": append(again, failed...), "said": said})
		return
	}
	s.showEdit(w, r, http.StatusOK, map[string]any{"Again": again, "Button": "Try Again", "Left": left, "Said": said})
}

// named is the item a card's Name is for, stored first for a list's entry that isn't yet.
func (s *server) named(ctx context.Context, name string) (store.Item, error) {
	if source, address, ok := strings.Cut(name, " "); ok {
		return s.store.EntryItem(ctx, address, store.Item{Source: source}.Shelf())
	}
	id, err := strconv.ParseInt(name, 10, 64)
	if err != nil {
		return store.Item{}, sql.ErrNoRows
	}
	return s.store.Item(ctx, id)
}

// showEdit is the page after a form for several items, which can send it again for some of them.
func (s *server) showEdit(w http.ResponseWriter, r *http.Request, code int, shown map[string]any) {
	look, done := s.chooseLook(w, r, view{}, "thumbnails", "zoom")
	if done {
		return
	}
	places, err := s.places(r, view{Source: "search"}, "", store.Midnight(time.Now()))
	if err != nil {
		fail(w, err)
		return
	}
	back := backTo(r)
	if back == nil {
		back = cameFrom(r)
	}
	form := url.Values{}
	for _, name := range []string{"add", "do", "from", "remove", "to"} {
		if value := r.FormValue(name); value != "" {
			form.Set(name, value)
		}
	}
	shown["Back"], shown["Form"], shown["Look"], shown["Places"] = back.String(), form, look, places
	shown["Title"] = shown["Said"].(string) + " · Today"
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	s.render(w, "edit.gohtml", shown)
}
