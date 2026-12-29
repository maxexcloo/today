package web

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/maxexcloo/today/internal/clean"
	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
	"golang.org/x/net/html"
)

// save bookmarks and likes any link, and adds it to a list if one is given.
func (s *server) save(w http.ResponseWriter, r *http.Request) {
	address := strings.TrimSpace(r.FormValue("url"))
	link, err := url.Parse(address)
	if err != nil || link.Scheme != "http" && link.Scheme != "https" || link.Hostname() == "" {
		http.Error(w, "Enter a link starting with http:// or https://.", http.StatusBadRequest)
		return
	}
	var into *store.List
	if chosen := r.FormValue("list"); chosen != "" {
		l, err := s.list(r.Context(), chosen)
		if err == nil && (l.Service != "karakeep" || !l.Editable) {
			err = sql.ErrNoRows
		}
		if err != nil {
			fail(w, err)
			return
		}
		into = &l
	}
	i, err := s.linked(r.Context(), address)
	if err == nil {
		err = s.store.SaveLink(r.Context(), i, into)
	}
	if err != nil {
		fail(w, err)
		return
	}
	s.registry.SendNow(integration.Karakeep)
	changed(w, r, i.ID)
}

// saveItem keeps whether the reader wants an item saved, for Karakeep to be sent. An episode is starred in Pocket
// Casts instead, so it needs no Karakeep, and a list there doesn't hold it. A video goes in playlists instead, though
// one saved before can still be taken off.
func (s *server) saveItem(w http.ResponseWriter, r *http.Request) {
	value := r.FormValue("value")
	if value != "0" && value != "1" {
		http.Error(w, "Bad request", http.StatusBadRequest)
		return
	}
	i, err := s.posted(r)
	if err == nil {
		err = s.keep(r.Context(), i, value == "1")
	}
	if errors.Is(err, errHeld) {
		http.Error(w, "A Karakeep list holds this, so it stays saved. Take it out of its lists first.", http.StatusConflict)
		return
	}
	if err != nil {
		fail(w, err)
		return
	}
	s.registry.SendNow(integration.Karakeep, integration.YouTube, integration.PocketCasts, integration.Miniflux)
	changed(w, r, i.ID)
}

// errHeld is for turning Save off for what a Karakeep list holds.
var errHeld = errors.New("a Karakeep list holds it")

// keep saves an item, or takes it off unless a Karakeep list holds it.
func (s *server) keep(ctx context.Context, i store.Item, on bool) error {
	held, already := false, i.Bookmarked != 0
	if i.Source != "podcast" {
		if !s.registry.Has(integration.Karakeep) || i.Source == "youtube" && on {
			return sql.ErrNoRows
		}
		kept, err := s.store.Kept(ctx, i.URL)
		if err != nil {
			return err
		}
		held, already = kept[i.URL]
	}
	if on {
		return s.store.Bookmark(ctx, i.ID, already)
	}
	if held {
		return errHeld
	}
	return s.store.Unbookmark(ctx, i.ID)
}

// linked is the item for an address, stored first if there is none. A Hacker News thread is its
// story, so that its comments open here.
func (s *server) linked(ctx context.Context, address string) (store.Item, error) {
	if id := store.ThreadID(address); id != "" {
		address = store.HackerNewsThread + id
		if i, err := s.threadStory(ctx, id); !errors.Is(err, sql.ErrNoRows) {
			return i, err
		}
	}
	if i, err := s.store.ByAddress(ctx, address); !errors.Is(err, sql.ErrNoRows) {
		return i, err
	}
	return s.store.Keep(ctx, store.Item{
		Source: "link", ExternalID: address, Title: cmp.Or(s.pageTitle(ctx, address), address), URL: address, Section: store.Domain(address), At: time.Now(),
	})
}

// threadStory is the story of a Hacker News thread, stored first if it isn't here, or sql.ErrNoRows if the ID isn't
// one's.
func (s *server) threadStory(ctx context.Context, id string) (store.Item, error) {
	i, err := s.store.ByID(ctx, "hn", id)
	library, ok := integration.Find[integration.Library](s.registry, integration.HackerNews)
	if !errors.Is(err, sql.ErrNoRows) || !ok {
		return i, err
	}
	if i, err = library.Story(ctx, id); err != nil {
		return store.Item{}, err
	}
	if i.Title == "" {
		return store.Item{}, sql.ErrNoRows
	}
	return s.store.Keep(ctx, i)
}

// pageTitle is a page's title, or "" if it can't be read soon.
func (s *server) pageTitle(ctx context.Context, address string) string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	content, err := integration.Request(ctx, s.client, http.MethodGet, address, nil, nil)
	if err != nil {
		log.Printf("Page title: %v", err)
		return ""
	}
	page, err := html.Parse(bytes.NewReader(content[:min(len(content), 1<<20)]))
	if err != nil {
		return ""
	}
	// Pictures in a page can have titles too.
	title := clean.Text(clean.Find(page, func(n *html.Node) bool { return n.Data == "title" && n.Namespace == "" }))
	if !utf8.ValidString(title) {
		return ""
	}
	return strings.Join(strings.Fields(title), " ")
}

// posted is the item a form is about: the one in its path, or for an ID of 0 the entry it names, which can also be
// any story on Hacker News by its thread's address.
func (s *server) posted(r *http.Request) (store.Item, error) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if url := r.FormValue("url"); id == 0 && url != "" {
		source := r.FormValue("source")
		i, err := s.store.EntryItem(r.Context(), url, store.Item{Source: source}.Shelf())
		if thread := store.ThreadID(url); errors.Is(err, sql.ErrNoRows) && source == "hn" && thread != "" {
			return s.threadStory(r.Context(), thread)
		}
		return i, err
	}
	return s.store.Item(r.Context(), id)
}

// mark changes whether an item is read, then tells Miniflux.
func (s *server) mark(change func(context.Context, int64) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		i, err := s.posted(r)
		if err == nil {
			err = change(r.Context(), i.ID)
		}
		if err != nil {
			fail(w, err)
			return
		}
		s.registry.SendNow(integration.Miniflux)
		changed(w, r, i.ID)
	}
}

// rate keeps whether the reader likes an item. Liking news or a link saves it too, unless its link already is.
// Karakeep is sent it later, so the like holds whatever comes of that.
func (s *server) rate(w http.ResponseWriter, r *http.Request) {
	rating, ok := map[string]int{"-1": -1, "0": 0, "1": 1}[r.FormValue("value")]
	s.press(w, r, ok, func(i store.Item) error {
		if rating == 1 && (story{i}).Keeps() && s.registry.Has(integration.Karakeep) {
			kept, err := s.store.Kept(r.Context(), i.URL)
			if err != nil {
				return err
			}
			if _, already := kept[i.URL]; !already {
				return s.store.LikeSaving(r.Context(), i.ID)
			}
		}
		return s.store.Rate(r.Context(), i.ID, rating)
	})
}

// watch keeps whether an item is in Queue, or an episode was played.
func (s *server) watch(w http.ResponseWriter, r *http.Request) {
	value := r.FormValue("value")
	s.press(w, r, value == "" || value == "later" || value == "watched", func(i store.Item) error {
		if value == "watched" && i.Source != "podcast" {
			return sql.ErrNoRows
		}
		return s.store.Watch(r.Context(), i.ID, value)
	})
}

// press makes a change the reader chose, if it is one there is, and has the services sent it.
func (s *server) press(w http.ResponseWriter, r *http.Request, ok bool, change func(store.Item) error) {
	if !ok {
		http.Error(w, "Bad request", http.StatusBadRequest)
		return
	}
	i, err := s.posted(r)
	if err == nil {
		err = change(i)
	}
	if err != nil {
		fail(w, err)
		return
	}
	s.registry.SendNow(integration.Karakeep, integration.YouTube, integration.PocketCasts, integration.Miniflux)
	changed(w, r, i.ID)
}
