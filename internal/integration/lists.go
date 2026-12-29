package integration

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"time"

	"github.com/maxexcloo/today/internal/store"
)

// ListSync keeps a service's lists here and there the same.
type ListSync struct {
	Every   time.Duration // How often they are read. The reader's changes are sent at once.
	Service string
	Shelf   Shelf
	Signal  *Signal
	Store   *store.Store
	// Settled runs once the changes are sent, for what else depends on them. It can be nil.
	Settled func(ctx context.Context) error

	read time.Time
}

// Read is when the lists were last read.
func (l *ListSync) Read() time.Time { return l.read }

// Reset has the lists read the next time.
func (l *ListSync) Reset() { l.read = time.Time{} }

// Due is whether the lists are read the next time.
func (l *ListSync) Due() bool { return time.Since(l.read) >= l.Every }

// Sync makes new lists, reads every list when that is due, and sends the reader's changes.
func (l *ListSync) Sync(ctx context.Context) error {
	created, err := l.Store.Unmade(ctx, l.Service)
	if err == nil && (len(created) > 0 || l.Due()) {
		if err = l.readLists(ctx); err == nil {
			l.read = time.Now()
		}
	}
	return errors.Join(err, l.sendChanges(ctx))
}

// editor is the service for changing its lists, which some only have changed there.
func (l *ListSync) editor() (Editor, error) {
	if e, ok := l.Shelf.(Editor); ok {
		return e, nil
	}
	return nil, fmt.Errorf("the lists of %s: %w", l.Service, errors.ErrUnsupported)
}

func (l *ListSync) readLists(ctx context.Context) error {
	remote, err := l.Shelf.Lists(ctx)
	if err != nil {
		return err
	}
	local, err := l.Store.Lists(ctx, l.Service)
	if err != nil {
		return err
	}
	if len(remote) == 0 && slices.ContainsFunc(local, func(h store.List) bool { return h.Remote != "" }) {
		return fmt.Errorf("kept the lists here, as %s gave none", l.Service)
	}
	if l.Service == Karakeep {
		if err := l.Store.ReadingLists(ctx); err != nil {
			return err
		}
	}
	for _, r := range remote {
		n := slices.IndexFunc(local, func(h store.List) bool { return h.Remote == r.Remote })
		if n < 0 { // Made there, perhaps from here by a request whose answer was lost.
			n = slices.IndexFunc(local, func(h store.List) bool { return h.Remote == "" && h.Title == r.Title })
		}
		id := int64(0)
		if n >= 0 {
			id = local[n].ID
		}
		known, err := l.Store.TakeList(ctx, l.Service, id, r)
		if err != nil {
			return err
		}
		if n >= 0 && known {
			local[n].Remote = r.Remote
		}
	}
	for _, h := range local {
		if h.Remote == "" {
			if err := l.create(ctx, h); err != nil {
				return err
			}
		} else if !slices.ContainsFunc(remote, func(r store.List) bool { return r.Remote == h.Remote }) && time.Since(time.Unix(h.ReadAt, 0)) > 10*time.Minute {
			// Deleted there. One made moments ago may not be listed yet.
			if err := l.Store.DropList(ctx, h.ID); err != nil {
				return err
			}
		}
	}
	if err := l.Store.PruneLists(ctx); err != nil {
		return err
	}
	if err := l.readEntries(ctx, remote); err != nil || l.Service != Karakeep {
		return err
	}
	return l.Store.ListsRead(ctx)
}

// create makes a list there that was made here.
func (l *ListSync) create(ctx context.Context, h store.List) error {
	e, err := l.editor()
	if err != nil {
		return err
	}
	made, err := e.Create(ctx, h.Title)
	if err != nil {
		return err
	}
	kept, err := l.Store.MadeList(ctx, h, made)
	if err == nil && !kept { // Deleted here meanwhile.
		err = e.Delete(ctx, made)
	}
	return err
}

// readEntries reads those of the lists that may have changed.
func (l *ListSync) readEntries(ctx context.Context, remote []store.List) error {
	local, err := l.Store.Lists(ctx, l.Service)
	if err != nil {
		return err
	}
	var failed error
	for _, h := range local {
		n := slices.IndexFunc(remote, func(r store.List) bool { return r.Remote == h.Remote })
		// The size misses one entry replacing another, so read each list daily too.
		if n < 0 || remote[n].Size == h.Size && h.Size >= 0 && time.Since(time.Unix(h.ReadAt, 0)) < 24*time.Hour {
			continue
		}
		entries, err := l.Shelf.Entries(ctx, h.Remote)
		if err == nil && len(entries) == 0 && remote[n].Size > 0 {
			err = fmt.Errorf("kept the entries of %s here, as %s gave none", h.Title, l.Service)
		}
		if err == nil {
			err = l.Store.Fill(ctx, h.ID, remote[n].Size, entries)
		}
		failed = cmp.Or(failed, err)
	}
	return failed
}

func (l *ListSync) sendChanges(ctx context.Context) error {
	failed, err := l.sendAll(ctx)
	if err != nil {
		return err
	}
	moved, err := l.Store.SettleMoves(ctx, l.Service)
	if moved {
		l.Signal.SendNow()
	}
	if err == nil && l.Settled != nil {
		err = l.Settled(ctx)
	}
	return errors.Join(failed, err)
}

// sendAll sends new titles, then the changed entries. What the service refuses must not hold up the rest, so
// err is only for what stops them all.
func (l *ListSync) sendAll(ctx context.Context) (failed, err error) {
	renamed, err := l.Store.Renamed(ctx, l.Service)
	if err != nil {
		return nil, err
	}
	changes, err := l.Store.Changes(ctx, l.Service)
	if err != nil || len(renamed)+len(changes) == 0 {
		return nil, err
	}
	e, err := l.editor()
	if err != nil {
		return nil, err
	}
	for _, h := range renamed {
		err := e.Rename(ctx, h.Remote, h.Title)
		if err == nil {
			err = l.Store.RenameSent(ctx, h)
		}
		failed = cmp.Or(failed, err)
	}
	for _, c := range changes {
		if c.Wanted {
			err = l.sendAdded(ctx, e, c)
		} else {
			err = l.sendRemoved(ctx, e, c)
		}
		var status *StatusError
		if err != nil && !errors.As(err, &status) {
			return nil, err // The service is down.
		}
		failed = cmp.Or(failed, err)
	}
	return failed, nil
}

func (l *ListSync) sendAdded(ctx context.Context, e Editor, c store.Change) error {
	i, err := l.Store.Item(ctx, c.Item)
	if err != nil {
		return err
	}
	key, err := e.Find(ctx, c.List.Remote, i)
	if err != nil {
		return err
	}
	found := key != ""
	if !found {
		if wanted, err := l.Store.Adding(ctx, c); err != nil || !wanted {
			return err // Without an error, the reader has undone it.
		}
		if key, err = e.Add(ctx, c.List.Remote, i); errors.Is(err, ErrRefused) {
			log.Printf("List: %v", err)
			return errors.Join(l.Store.Refuse(ctx, c.List.ID, c.URL, errors.Is(err, ErrFull)), l.Store.Done(ctx, c))
		} else if err != nil {
			return err
		}
	}
	return l.Store.Added(ctx, c, i, key, found && !c.Sent)
}

func (l *ListSync) sendRemoved(ctx context.Context, e Editor, c store.Change) error {
	keys, err := l.Store.Keys(ctx, c)
	if err != nil {
		return err
	}
	// Without either, it has gone from the list since.
	if len(keys) > 0 || c.Sent {
		if err := e.Remove(ctx, c.List.Remote, c.URL, keys); err != nil {
			return err
		}
	}
	return l.Store.Removed(ctx, c)
}
