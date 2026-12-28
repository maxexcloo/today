package karakeep

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"

	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
)

// An entry's key in one of these is its bookmark's ID.
type list struct {
	ID, Name, Type, ParentID, UserRole string
}

// Lists are the reader's lists.
func (k *Service) Lists(ctx context.Context) ([]store.List, error) {
	var found struct{ Lists []list }
	if err := k.call(ctx, http.MethodGet, "/lists", nil, &found); err != nil {
		return nil, err
	}
	byID := map[string]list{}
	for _, l := range found.Lists {
		byID[l.ID] = l
	}
	var lists []store.List
	for _, l := range found.Lists {
		parents := ""
		for p, depth := byID[l.ParentID], 0; p.ID != "" && depth < 10; p, depth = byID[p.ParentID], depth+1 {
			parents = p.Name + " / " + parents
		}
		lists = append(lists, store.List{
			Remote: l.ID, Parent: l.ParentID, Parents: parents, Title: l.Name, Size: -1, Owned: l.UserRole == "owner",
			Editable: l.Type == "manual" && (l.UserRole == "owner" || l.UserRole == "editor"),
		})
	}
	return lists, nil
}

// Entries are a list's links.
func (k *Service) Entries(ctx context.Context, remote string) ([]store.Entry, error) {
	entries, _, err := k.bookmarks(ctx, "/lists/"+url.PathEscape(remote)+"/bookmarks")
	return entries, err
}

// Create makes a list.
func (k *Service) Create(ctx context.Context, title string) (string, error) {
	var made struct{ ID string }
	err := k.call(ctx, http.MethodPost, "/lists", map[string]string{"name": title, "icon": "📋"}, &made)
	return made.ID, err
}

// Rename gives a list a title.
func (k *Service) Rename(ctx context.Context, remote, title string) error {
	return k.call(ctx, http.MethodPatch, "/lists/"+url.PathEscape(remote), map[string]string{"name": title}, nil)
}

// Delete leaves the list's bookmarks in Karakeep, and puts the lists nested in it at the top.
func (k *Service) Delete(ctx context.Context, remote string) error {
	err := k.call(ctx, http.MethodDelete, "/lists/"+url.PathEscape(remote), nil, nil)
	if !integration.IsStatus(err, http.StatusNotFound) {
		return err
	}
	// It is already gone, unless a proxy answered for Karakeep.
	lists, unread := k.Lists(ctx)
	if unread != nil {
		return unread
	}
	if slices.ContainsFunc(lists, func(l store.List) bool { return l.Remote == remote }) {
		return err
	}
	return nil
}

// Find bookmarks the item first if needed.
func (k *Service) Find(ctx context.Context, remote string, i store.Item) (string, error) {
	// One seen in a list is surely the item's, as Karakeep may give another with a similar address.
	known, err := k.store.SeenInList(ctx, i.ID)
	if err != nil {
		return "", err
	}
	if !known {
		if err := k.addBookmark(ctx, i); err != nil {
			return "", err
		}
	}
	id, _, err := k.store.BookmarkOf(ctx, i.ID)
	if err != nil {
		return "", err
	}
	lists, err := k.listsHolding(ctx, id)
	if err != nil || !slices.ContainsFunc(lists, func(l list) bool { return l.ID == remote }) {
		return "", err
	}
	return id, nil
}

// Add puts an item's bookmark in a list.
func (k *Service) Add(ctx context.Context, remote string, i store.Item) (string, error) {
	id, _, err := k.store.BookmarkOf(ctx, i.ID)
	if err != nil {
		return "", err
	}
	return id, k.call(ctx, http.MethodPut, "/lists/"+url.PathEscape(remote)+"/bookmarks/"+url.PathEscape(id), nil, nil)
}

// Remove takes a link's bookmark out of a list.
func (k *Service) Remove(ctx context.Context, remote, link string, keys []string) error {
	if len(keys) == 0 {
		id, err := k.bookmarkID(ctx, link)
		if err != nil || id == "" {
			return err
		}
		keys = []string{id}
	}
	for _, key := range keys {
		err := k.call(ctx, http.MethodDelete, "/lists/"+url.PathEscape(remote)+"/bookmarks/"+url.PathEscape(key), nil, nil)
		var status *integration.StatusError
		if errors.As(err, &status) && status.Code == http.StatusBadRequest {
			err = nil // It is already out of the list.
		}
		if err := k.gone(ctx, err, link); err != nil {
			return err
		}
	}
	return nil
}
