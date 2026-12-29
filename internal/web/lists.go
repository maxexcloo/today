package web

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
)

const maxListTitle = 100 // Karakeep's limit; YouTube's is longer.

// list is a connected service's list, or an error when there is none with the ID.
func (s *server) list(ctx context.Context, id string) (store.List, error) {
	lists, err := s.lists(ctx)
	if err != nil {
		return store.List{}, err
	}
	for _, l := range lists {
		if itoa(l.ID) == id {
			return l, nil
		}
	}
	return store.List{}, sql.ErrNoRows
}

// fileItem adds an item to a list or removes it, as a video's Playlists does. Adding one to a Karakeep list
// bookmarks and likes it too, and adding a video to a playlist likes it.
func (s *server) fileItem(w http.ResponseWriter, r *http.Request) {
	add := r.FormValue("add")
	i, err := s.posted(r)
	var l store.List
	if err == nil {
		l, err = s.list(r.Context(), cmp.Or(add, r.FormValue("remove")))
	}
	if err == nil {
		err = s.fileIn(r.Context(), l, i, add != "")
	}
	if err != nil {
		fail(w, err)
		return
	}
	s.registry.SendNow(l.Service)
	// The page of an item's lists leads back to the one before it.
	if back := backTo(r); back != nil {
		back.Fragment = itoa(i.ID)
		http.Redirect(w, r, back.String(), http.StatusSeeOther)
		return
	}
	changed(w, r, i.ID)
}

// backTo is the page here that a form says it is to go back to, or nil.
func backTo(r *http.Request) *url.URL {
	back, err := url.Parse(r.FormValue("back"))
	if err != nil || back.Host != "" || !strings.HasPrefix(back.Path, "/") || strings.HasPrefix(back.Path, "//") {
		return nil
	}
	return &url.URL{Path: back.Path, RawQuery: back.RawQuery}
}

// fileIn adds an item to a list of its service, or removes it.
func (s *server) fileIn(ctx context.Context, l store.List, i store.Item, add bool) error {
	if l.Service != i.Shelf() {
		return sql.ErrNoRows
	}
	if l.Service == "karakeep" && add {
		return s.store.Shelve(ctx, l, i)
	}
	return s.store.Want(ctx, l, i.URL, i.ID, add)
}

// itemLists are the lists an item can go in, or for an episode those that hold it: only them for the script, which puts
// them in the item's menu, or a page of them without it. Asking stores nothing.
func (s *server) itemLists(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var i store.Item
	var err error
	if address := r.FormValue("url"); id == 0 && address != "" {
		i, err = s.store.EntryOf(r.Context(), address, store.Item{Source: r.FormValue("source")}.Shelf())
	} else {
		i, err = s.store.Item(r.Context(), id)
	}
	if err != nil {
		fail(w, err)
		return
	}
	lists, err := s.lists(r.Context())
	if err != nil {
		fail(w, err)
		return
	}
	in, err := s.store.Placed(r.Context(), []string{i.URL})
	if err != nil {
		fail(w, err)
		return
	}
	c := card{story: story{i}}
	shown := map[string]any{"Card": c, "Choices": listsFor(lists, in, i)}
	w.Header().Set("Cache-Control", "no-store")
	if r.Header.Get("Sec-Fetch-Dest") == "empty" {
		s.render(w, "filing", shown)
		return
	}
	look, done := s.chooseLook(w, r, view{}, "thumbnails", "zoom")
	if done {
		return
	}
	places, err := s.shelfPlaces(r, view{}, i.Shelf(), lists)
	if err != nil {
		fail(w, err)
		return
	}
	back := cameFrom(r)
	shown["Back"] = back.String()
	if i.ID != 0 {
		back.Fragment = itoa(i.ID)
	}
	name := map[string]string{"karakeep": "Add to List", "podcast": "Lists", "youtube": "Playlists"}[i.Shelf()]
	shown["Return"], shown["Look"], shown["Name"], shown["Places"] = back.String(), look, name, places
	shown["Queue"], shown["Saved"], shown["Title"] = i.Shelf() != "karakeep", i.Shelf() == "karakeep", name+": "+c.Headline()+" · Today"
	s.render(w, "filing.gohtml", shown)
}

// shelfPlaces is the sidebar of a service's lists: Queue's or Saved's.
func (s *server) shelfPlaces(r *http.Request, v view, service string, lists []store.List) (places []sideSection, err error) {
	if service == "karakeep" {
		places, _, err = s.savedPlaces(r, v, lists)
	} else {
		places, _, err = s.queuePlaces(r, v, lists)
	}
	return places, err
}

// renameList gives a list the title posted.
func (s *server) renameList(w http.ResponseWriter, r *http.Request) {
	l, err := s.ownList(r)
	if err != nil {
		fail(w, err)
		return
	}
	title, ok := listTitle(w, r)
	if !ok {
		return
	}
	if err := s.store.RenameList(r.Context(), l.ID, title); err != nil {
		fail(w, err)
		return
	}
	s.registry.SendNow(l.Service)
	http.Redirect(w, r, view{List: &l, Sort: cameFrom(r).Query().Get("sort"), Unread: cameFrom(r).Query().Get("unread") == "1"}.address(), http.StatusSeeOther)
}

// ownList is the list in a request's path, if it can be renamed and deleted.
func (s *server) ownList(r *http.Request) (store.List, error) {
	l, err := s.list(r.Context(), r.PathValue("id"))
	if err == nil && !l.Owned {
		err = sql.ErrNoRows
	}
	return l, err
}

// manageList is a page to rename a list, or to delete it after asking first.
func (s *server) manageList(deleting bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		l, err := s.ownList(r)
		if err != nil {
			fail(w, err)
			return
		}
		s.showManage(w, r, http.StatusOK, l, deleting, "")
	}
}

func (s *server) showManage(w http.ResponseWriter, r *http.Request, code int, l store.List, deleting bool, failed string) {
	look, done := s.chooseLook(w, r, view{List: &l}, "thumbnails", "zoom")
	if done {
		return
	}
	var places []sideSection
	lists, err := s.lists(r.Context())
	if err == nil {
		places, err = s.shelfPlaces(r, view{List: &l}, l.Service, lists)
	}
	if err != nil {
		fail(w, err)
		return
	}
	title := "Rename "
	if deleting {
		title = "Delete "
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	s.render(w, "list.gohtml", map[string]any{
		"Deleting": deleting, "Failed": failed, "List": l, "Look": look, "Places": places,
		"Queue": l.Service != "karakeep", "Saved": l.Service == "karakeep", "Title": title + l.Title + " · Today",
	})
}

// deleteList deletes a list there and then here, or says why it is still in both.
func (s *server) deleteList(w http.ResponseWriter, r *http.Request) {
	home := map[string]string{"karakeep": "/saved", "youtube": "/queue"}
	l, err := s.ownList(r)
	if errors.Is(err, sql.ErrNoRows) {
		// Pressing twice deletes it once.
		if service, unknown := s.store.DeletedFrom(r.Context(), r.PathValue("id")); unknown == nil {
			http.Redirect(w, r, home[service], http.StatusSeeOther)
			return
		}
	}
	if err != nil {
		fail(w, err)
		return
	}
	// Leaving the page doesn't stop it halfway.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 30*time.Second)
	defer cancel()
	if l.Remote != "" {
		editor, ok := integration.Find[integration.Editor](s.registry, l.Service)
		if !ok {
			fail(w, sql.ErrNoRows)
			return
		}
		err = editor.Delete(ctx, l.Remote)
	}
	if err != nil {
		log.Printf("Deleting a list: %v", err)
		s.showManage(w, r, http.StatusBadGateway, l, true, s.registry.Name(l.Service)+" didn't delete it, so it is still here. Try again shortly.")
		return
	}
	forgotten, err := s.store.Forget(ctx, l)
	if err != nil {
		fail(w, err)
		return
	}
	if !forgotten { // It was made there since it was looked up.
		s.showManage(w, r, http.StatusConflict, l, true, "It was still being added to "+s.registry.Name(l.Service)+". Try again.")
		return
	}
	http.Redirect(w, r, home[l.Service], http.StatusSeeOther)
}

// listTitle is the title posted, if both services accept it.
func listTitle(w http.ResponseWriter, r *http.Request) (string, bool) {
	title := strings.TrimSpace(r.FormValue("title"))
	if title == "" || utf8.RuneCountInString(title) > maxListTitle || strings.ContainsAny(title, "<>") {
		http.Error(w, "Choose a title of up to 100 characters, without < or >.", http.StatusBadRequest)
		return "", false
	}
	return title, true
}

// edits is whether a service's lists can be changed from here now.
func (s *server) edits(ctx context.Context, service string) bool {
	_, ok := integration.Find[integration.Editor](s.registry, service)
	return ok && s.registry.Connected(ctx, service)
}

// createList makes a list with the title posted.
func (s *server) createList(w http.ResponseWriter, r *http.Request) {
	service := r.FormValue("service")
	if !s.edits(r.Context(), service) {
		http.Error(w, "Bad request", http.StatusBadRequest)
		return
	}
	title, ok := listTitle(w, r)
	if !ok {
		return
	}
	id, err := s.store.CreateList(r.Context(), service, title)
	if err != nil {
		fail(w, err)
		return
	}
	s.registry.SendNow(service)
	http.Redirect(w, r, store.List{ID: id}.Address(), http.StatusSeeOther)
}

// moveItem moves an item to another list from the one shown and those nested in it.
func (s *server) moveItem(w http.ResponseWriter, r *http.Request) {
	from, err := strconv.ParseInt(r.FormValue("from"), 10, 64)
	if err != nil {
		http.Error(w, "Bad request", http.StatusBadRequest)
		return
	}
	i, err := s.posted(r)
	var to store.List
	if err == nil {
		to, err = s.list(r.Context(), r.FormValue("to"))
	}
	if err == nil {
		_, err = s.move(r.Context(), i, from, to)
	}
	if err != nil {
		fail(w, err)
		return
	}
	s.registry.SendNow(to.Service)
	changed(w, r, i.ID)
}

// move moves an item to a list of its service, and gives whether the one shown held it.
func (s *server) move(ctx context.Context, i store.Item, from int64, to store.List) (bool, error) {
	if !to.Editable || to.Service != i.Shelf() {
		return false, sql.ErrNoRows
	}
	return s.store.Move(ctx, i, from, to)
}

// lists are those of the services connected now, by name with the empty ones last.
func (s *server) lists(ctx context.Context) ([]store.List, error) {
	var services []string
	for _, each := range s.registry.All() {
		if _, ok := each.(integration.Shelf); ok && s.registry.Connected(ctx, each.Meta().ID) {
			services = append(services, each.Meta().ID)
		}
	}
	lists, err := s.store.Lists(ctx, services...)
	slices.SortStableFunc(lists, func(x, y store.List) int {
		if (x.Count == 0) != (y.Count == 0) {
			return cmp.Compare(y.Count, x.Count)
		}
		return cmp.Compare(strings.ToLower(x.Name()), strings.ToLower(y.Name()))
	})
	return lists, err
}
