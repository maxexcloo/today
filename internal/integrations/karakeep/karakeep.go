// Package karakeep keeps bookmarks and lists in step with Karakeep. Only pressing Save off here may delete a
// bookmark that wasn't added here, and never one that a list holds.
package karakeep

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/url"
	"time"

	"github.com/maxexcloo/today/internal/config"
	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
)

// Service is the reader's Karakeep.
type Service struct {
	*integration.Signal
	integration.Tracker

	ListSync *integration.ListSync // Keeps the lists here and there the same.

	client *http.Client
	conf   config.Service
	store  *store.Store
}

const every = 5 * time.Minute

// New is one that isn't started yet.
func New(conf config.Service, client *http.Client, st *store.Store) *Service {
	k := &Service{Signal: integration.NewSignal(), client: integration.KeyClient(client), conf: conf, store: st}
	k.Track(integration.Karakeep, "Karakeep")
	k.ListSync = &integration.ListSync{Every: every, Service: integration.Karakeep, Shelf: k, Signal: k.Signal, Store: st}
	return k
}

// Meta describes it.
func (k *Service) Meta() integration.Meta {
	return integration.Meta{ID: integration.Karakeep, Name: "Karakeep", Configured: k.conf.URL != "", Env: []string{"KARAKEEP_URL", "KARAKEEP_API_KEY"}}
}

// Connected is whether it is set up, as its key is its sign-in.
func (k *Service) Connected(context.Context) bool { return k.conf.URL != "" }

// Reports is its status for the footer.
func (k *Service) Reports() []integration.Status { return []integration.Status{k.Status()} }

// Start keeps bookmarks and lists the same here and there in the background.
func (k *Service) Start(ctx context.Context) { go k.run(ctx) }

func (k *Service) run(ctx context.Context) {
	for {
		if k.Everything() {
			k.ListSync.Reset()
		}
		due := k.ListSync.Due()
		// Lists go first, so that a bookmark is kept if one is about to hold it.
		err := k.ListSync.Sync(ctx)
		if due {
			err = errors.Join(err, k.ReadBookmarks(ctx))
		}
		err = errors.Join(err, k.SyncBookmarks(ctx))
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			log.Printf("Karakeep: %v", err)
		}
		next := integration.Until(k.ListSync.Read(), every)
		k.Note(next, err)
		if !k.Wait(ctx, next) {
			return
		}
	}
}

func (k *Service) call(ctx context.Context, method, path string, body, into any) error {
	content, err := integration.Request(ctx, k.client, method, k.conf.URL+"/api/v1"+path, http.Header{"Authorization": {"Bearer " + k.conf.Key}}, body)
	if err != nil || into == nil {
		return err
	}
	return json.Unmarshal(content, into)
}

// gone clears a not found error if Karakeep is up, as a proxy may answer for it while it is down.
func (k *Service) gone(ctx context.Context, err error, link string) error {
	var status *integration.StatusError
	if errors.As(err, &status) && status.Code == http.StatusNotFound {
		_, err = k.bookmarkID(ctx, link)
	}
	return err
}

// bookmarkID is the bookmark Karakeep has for an address, or "".
func (k *Service) bookmarkID(ctx context.Context, link string) (string, error) {
	var held struct{ BookmarkID string }
	err := k.call(ctx, http.MethodGet, "/bookmarks/check-url?url="+url.QueryEscape(link), nil, &held)
	return held.BookmarkID, err
}

// address is a bookmark's own address, which may differ slightly from the item's.
func (k *Service) address(ctx context.Context, id string) (string, error) {
	var found struct {
		ID      string
		Content struct{ URL string }
	}
	err := k.call(ctx, http.MethodGet, "/bookmarks/"+url.PathEscape(id), nil, &found)
	if err == nil && (found.ID != id || found.Content.URL == "") {
		err = errors.New("no address in the answer for a bookmark")
	}
	return found.Content.URL, err
}

// listsHolding are the manual lists holding a bookmark.
func (k *Service) listsHolding(ctx context.Context, id string) ([]list, error) {
	var found struct{ Lists []list }
	err := k.call(ctx, http.MethodGet, "/bookmarks/"+url.PathEscape(id)+"/lists", nil, &found)
	if err == nil && found.Lists == nil {
		err = errors.New("no lists in the answer for a bookmark's")
	}
	return found.Lists, err
}

// bookmarks reads every page of them, giving the links and every ID.
func (k *Service) bookmarks(ctx context.Context, from string) (entries []store.Entry, ids []string, err error) {
	for cursor := ""; ; {
		var page struct {
			Bookmarks []struct {
				ID, Title string
				CreatedAt time.Time
				Content   struct{ Title, Type, URL string }
			}
			NextCursor string
		}
		path := from + "?limit=100"
		if cursor != "" {
			path += "&cursor=" + url.QueryEscape(cursor)
		}
		if err := k.call(ctx, http.MethodGet, path, nil, &page); err != nil {
			return nil, nil, err
		}
		for _, b := range page.Bookmarks {
			ids = append(ids, b.ID)
			if b.Content.Type == "link" {
				entries = append(entries, store.Entry{
					Key: b.ID, URL: b.Content.URL, Title: cmp.Or(b.Title, b.Content.Title, b.Content.URL), Section: store.Domain(b.Content.URL), At: b.CreatedAt,
				})
			}
		}
		if cursor = page.NextCursor; cursor == "" {
			return entries, ids, nil
		}
	}
}
