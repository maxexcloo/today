package youtube

import (
	"cmp"
	"context"
	"errors"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
)

// SyncQueue adds queued videos to the playlist and removes ones no longer queued.
func (y *Service) SyncQueue(ctx context.Context) error {
	items, err := y.store.ToQueue(ctx)
	if err != nil || len(items) == 0 {
		return err
	}
	// Removals go first, as they make room in a full playlist.
	slices.SortStableFunc(items, func(x, z store.Item) int { return cmp.Compare(len(z.PlaylistItem), len(x.PlaylistItem)) })
	playlist, err := y.store.Setting(ctx, "youtube-playlist")
	if err != nil {
		return err
	}
	latest, err := y.store.Latest(ctx)
	if err != nil {
		return err
	}
	var created struct{ ID string }
	if playlist == "" {
		if err := y.call(ctx, http.MethodPost, "/playlists?part=snippet,status", integration.Object{
			"snippet": integration.Object{"title": store.QueueTitle}, "status": integration.Object{"privacyStatus": "private"},
		}, &created); err != nil {
			return err
		}
		playlist = created.ID
		if err := y.store.SetSetting(ctx, "youtube-playlist", playlist); err != nil {
			return err
		}
	}
	for _, i := range items {
		entry := ""
		var err error
		if i.Watch == "later" {
			if entry, err = y.Add(ctx, playlist, i); errors.Is(err, integration.ErrRefused) {
				log.Printf("Queue: %v", err)
				if err := y.store.Refuse(ctx, store.QueueOwn, i.URL, errors.Is(err, integration.ErrFull)); err != nil {
					return err
				}
				continue
			}
		} else {
			err = y.Remove(ctx, playlist, i.URL, []string{i.PlaylistItem})
		}
		if err != nil {
			return err
		}
		if err := y.store.SetPlaylistItem(ctx, i.ID, entry, latest); err != nil {
			return err
		}
	}
	return nil
}

// ReadQueue takes in what was added to the Today playlist or removed from it on YouTube, when its size
// has changed or a day has passed. An item with no entry there was never sent, or was removed
// from here, so only one whose entry has gone was removed on YouTube.
func (y *Service) ReadQueue(ctx context.Context) error {
	known := &y.queue
	playlist, err := y.store.Setting(ctx, "youtube-playlist")
	if err != nil || playlist == "" || !known.listed {
		return err
	}
	// Queue was pressed again on a video that may have been removed there before that.
	again, err := y.store.Requeued(ctx)
	if err != nil {
		return err
	}
	if !again && known.size == known.read && time.Since(known.at) < 24*time.Hour {
		return nil
	}
	done, err := y.store.Setting(ctx, "youtube-later-read")
	if err != nil {
		return err
	}
	latest, err := y.store.Latest(ctx)
	if err != nil {
		return err
	}
	size := known.size
	entries, err := y.Entries(ctx, playlist)
	if err != nil {
		return err
	}
	if len(entries) == 0 && size > 0 {
		return errors.New("kept Queue as it is, as YouTube gave none of its playlist")
	}
	there, byURL, urls := map[string]bool{}, map[string]store.Entry{}, []string{}
	for _, e := range entries {
		there[e.Key] = true
		if _, ok := byURL[e.URL]; !ok {
			byURL[e.URL] = e
			urls = append(urls, e.URL)
		}
	}
	items, err := y.store.MaybeQueued(ctx, urls)
	if err != nil {
		return err
	}
	var missing []string
	joined := map[string]bool{}
	for _, i := range items {
		link := store.VideoURL(i.Video())
		if i.PlaylistItem != "" && !there[i.PlaylistItem] {
			missing = append(missing, i.PlaylistItem)
		}
		joined[link] = joined[link] || i.PlaylistItem != "" || i.Watch == "later"
	}
	for ids := range slices.Chunk(missing, 50) {
		still, err := y.read(ctx, "/playlistItems?part=contentDetails&id="+url.QueryEscape(strings.Join(ids, ",")), 1)
		if err != nil {
			return err
		}
		if len(still) > 0 {
			return errors.New("kept Queue as it is, as YouTube gave only part of its playlist")
		}
	}
	held := map[string]bool{}
	for _, i := range items {
		held[store.VideoURL(i.Video())] = true
	}
	for _, link := range urls {
		if e := byURL[link]; !held[link] && e.Section != "" { // A private or deleted video has no channel.
			i, err := y.store.Keep(ctx, store.Item{Source: "youtube", ExternalID: store.PlaylistVideo + store.Item{URL: link}.Video(), Title: e.Title, URL: link, Section: e.Section, At: e.At})
			if err != nil {
				return err
			}
			items = append(items, i)
		}
	}

	waiting := false
	for _, i := range items {
		link := store.VideoURL(i.Video())
		key := byURL[link].Key
		if there[i.PlaylistItem] || i.PlaylistItem == "" && key == "" {
			continue
		}
		recent, pressed, err := y.store.QueueUnsettled(ctx, i.ID, integration.Settles)
		if err != nil {
			return err
		}
		watch := i.Watch
		switch {
		case recent:
			waiting = true
			continue
		case pressed || i.PlaylistItem == "" && i.Watch == "later":
			// SyncQueue carries out what the reader wants.
		case key == "" && i.Watch == "later":
			watch = ""
		case i.PlaylistItem == "" && joined[link]:
			continue
		case i.PlaylistItem == "":
			watch, joined[link] = "later", true
		}
		// Those there the first time aren't all starred at once.
		if err := y.store.TakeQueued(ctx, i, watch, key, watch != "later" || done != ""); err != nil {
			return err
		}
	}
	if waiting {
		return nil // Read it again next time.
	}
	known.read, known.at = size, time.Now()
	return errors.Join(y.store.QueueTold(ctx, latest), y.store.SetSetting(ctx, "youtube-later-read", "1"))
}
