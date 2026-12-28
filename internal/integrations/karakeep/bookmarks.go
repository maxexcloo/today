package karakeep

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/url"

	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
)

// ReadBookmarks takes in what Karakeep holds. An item whose bookmark was deleted there is no
// longer bookmarked here.
func (k *Service) ReadBookmarks(ctx context.Context) error {
	latest, err := k.store.Latest(ctx)
	if err != nil {
		return err
	}
	entries, ids, err := k.bookmarks(ctx, "/bookmarks")
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		if held, err := k.store.HasBookmarks(ctx); err != nil {
			return err
		} else if held {
			return errors.New("kept the bookmarks here, as Karakeep gave none")
		}
	}
	if err := k.store.SetKept(ctx, entries, ids); err != nil {
		return err
	}
	missing, err := k.store.Missing(ctx, ids)
	if err != nil {
		return err
	}
	for _, i := range missing {
		if err := k.checkGone(ctx, i); err != nil {
			return err
		}
	}
	return k.store.BookmarksTold(ctx, latest)
}

// checkGone asks Karakeep itself about a bookmark that wasn't among the others. If it was deleted
// there, the item keeps its place only if the reader bookmarked it again since, here or there.
func (k *Service) checkGone(ctx context.Context, i store.Item) error {
	id, _, err := k.store.BookmarkOf(ctx, i.ID)
	if err != nil || id == "" {
		return err
	}
	if err = k.call(ctx, http.MethodGet, "/bookmarks/"+url.PathEscape(id), nil, nil); err == nil || !integration.IsStatus(err, http.StatusNotFound) {
		return err
	}
	again, err := k.bookmarkID(ctx, i.URL) // Fails if a proxy answered for Karakeep.
	if err != nil {
		return err
	}
	return k.store.BookmarkGone(ctx, i.ID, id, again != "")
}

// SyncBookmarks adds bookmarks Karakeep doesn't have yet and deletes ones no longer wanted.
func (k *Service) SyncBookmarks(ctx context.Context) error {
	items, err := k.store.ToBookmark(ctx)
	if err != nil {
		return err
	}
	var failed error
	for _, i := range items {
		if i.Bookmarked != 0 {
			err = k.addBookmark(ctx, i)
		} else {
			err = k.removeBookmark(ctx, i)
		}
		var status *integration.StatusError
		if err != nil && !errors.As(err, &status) {
			return err
		}
		failed = cmp.Or(failed, err) // A link Karakeep refuses must not hold up the rest.
	}
	return failed
}

func (k *Service) addBookmark(ctx context.Context, i store.Item) error {
	if err := k.store.Bookmarking(ctx, i.ID); err != nil {
		return err
	}
	// Posting a link Karakeep already has would retitle, unarchive and redate it, so look first.
	held, err := k.bookmarkID(ctx, i.URL)
	if err != nil {
		return err
	}
	if held != "" {
		return k.store.SetBookmark(ctx, i.ID, held, false)
	}
	var added struct {
		ID            string
		AlreadyExists bool
	}
	body := map[string]string{"type": "link", "title": i.Title, "url": i.URL}
	if i.Title == i.URL {
		delete(body, "title") // Karakeep finds one itself.
	}
	if err := k.call(ctx, http.MethodPost, "/bookmarks", body, &added); err != nil {
		return err
	}
	return k.store.SetBookmark(ctx, i.ID, added.ID, !added.AlreadyExists)
}

// removeBookmark deletes an item's bookmark if it was created here or the reader pressed Save off.
func (k *Service) removeBookmark(ctx context.Context, i store.Item) error {
	id, origin, err := k.store.BookmarkOf(ctx, i.ID)
	if err != nil {
		return err
	}
	if origin != store.FoundThere {
		deleted, err := k.deleteBookmark(ctx, i, id, origin == store.PressedOff)
		if integration.IsStatus(err, http.StatusNotFound) {
			// It is already gone, unless Karakeep still finds it or a proxy answered for Karakeep.
			again, unread := k.bookmarkID(ctx, i.URL)
			if unread != nil {
				return unread
			}
			if again != id {
				deleted, err = true, nil
			}
		}
		if err != nil {
			return err
		}
		if deleted {
			if err := k.store.BookmarkDeleted(ctx, id); err != nil {
				return err
			}
		}
	}
	return k.store.BookmarkLeft(ctx, i.ID)
}

// deleteBookmark deletes a bookmark unless a list holds it, as that would take it out of its lists, or
// the link is wanted again. One that wasn't created here must also have exactly the item's address.
func (k *Service) deleteBookmark(ctx context.Context, i store.Item, id string, exact bool) (deleted bool, err error) {
	if exact {
		address, err := k.address(ctx, id)
		if err != nil {
			return false, err
		}
		if address != i.URL {
			return false, k.store.SetAddress(ctx, id, address)
		}
	}
	lists, err := k.listsHolding(ctx, id)
	if err != nil || len(lists) > 0 {
		return false, err
	}
	if needed, err := k.store.NeedsBookmark(ctx, i.URL, id); err != nil || needed {
		return false, err
	}
	err = k.call(ctx, http.MethodDelete, "/bookmarks/"+url.PathEscape(id), nil, nil)
	return err == nil, err
}
