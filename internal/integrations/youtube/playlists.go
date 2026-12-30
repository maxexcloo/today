package youtube

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
)

// Lists are the reader's playlists, except the one an earlier version made behind Queue. An entry's key in one is its ID there, as it
// can hold a video twice.
func (y *Service) Lists(ctx context.Context) ([]store.List, error) {
	own, err := y.store.Setting(ctx, "youtube-playlist")
	if err != nil {
		return nil, err
	}
	y.queue.listed = false
	var lists []store.List
	page := ""
	for range maxPages {
		var found struct {
			Items []struct {
				ID             string
				ContentDetails struct{ ItemCount int }
				Snippet        struct{ Title string }
			}
			NextPageToken string
		}
		if err := y.call(ctx, http.MethodGet, "/playlists?part=snippet,contentDetails&mine=true&maxResults=50&pageToken="+url.QueryEscape(page), nil, &found); err != nil {
			return nil, err
		}
		for _, i := range found.Items {
			if i.ID == own {
				y.queue.listed, y.queue.size = true, i.ContentDetails.ItemCount
			} else {
				lists = append(lists, store.List{Remote: i.ID, Title: i.Snippet.Title, Size: i.ContentDetails.ItemCount, Editable: true, Owned: true})
			}
		}
		if page = found.NextPageToken; page == "" {
			return lists, nil
		}
	}
	return nil, errPages
}

// Entries are a playlist's videos.
func (y *Service) Entries(ctx context.Context, remote string) ([]store.Entry, error) {
	entries, err := y.read(ctx, "/playlistItems?part=snippet,contentDetails&maxResults=50&playlistId="+url.QueryEscape(remote), 0)
	if err != nil {
		return nil, err
	}
	channels := map[string]string{}
	for _, e := range entries {
		if e.Channel != "" {
			channels[e.URL] = e.Channel
		}
	}
	return entries, y.store.SetChannels(ctx, channels)
}

// read gives the entries on the first pages, or on all of them for 0.
func (y *Service) read(ctx context.Context, path string, pages int) ([]store.Entry, error) {
	var entries []store.Entry
	page := ""
	for n := range maxPages {
		var found struct {
			Items []struct {
				ID             string
				ContentDetails struct {
					VideoID          string
					VideoPublishedAt time.Time
				}
				Snippet struct {
					PublishedAt                                        time.Time
					Title, VideoOwnerChannelID, VideoOwnerChannelTitle string
				}
			}
			NextPageToken string
		}
		if err := y.call(ctx, http.MethodGet, path+"&pageToken="+url.QueryEscape(page), nil, &found); err != nil {
			return nil, err
		}
		for _, i := range found.Items {
			at := i.ContentDetails.VideoPublishedAt
			if at.IsZero() { // The video is private or deleted.
				at = i.Snippet.PublishedAt
			}
			entries = append(entries, store.Entry{
				Key: i.ID, URL: store.VideoURL(i.ContentDetails.VideoID), Title: i.Snippet.Title, Section: i.Snippet.VideoOwnerChannelTitle, At: at, Channel: i.Snippet.VideoOwnerChannelID,
			})
		}
		if page = found.NextPageToken; page == "" || n+1 == pages {
			return entries, nil
		}
	}
	return nil, errPages
}

// Create makes a private playlist.
func (y *Service) Create(ctx context.Context, title string) (string, error) {
	var made struct{ ID string }
	err := y.call(ctx, http.MethodPost, "/playlists?part=snippet,status", integration.Object{
		"snippet": integration.Object{"title": title}, "status": integration.Object{"privacyStatus": "private"},
	}, &made)
	return made.ID, err
}

// Rename sends back the playlist's other details too, as YouTube clears any left out.
func (y *Service) Rename(ctx context.Context, remote, title string) error {
	var found struct {
		Items []struct{ Localizations, Snippet integration.Object }
	}
	if err := y.call(ctx, http.MethodGet, "/playlists?part=snippet,localizations&id="+url.QueryEscape(remote), nil, &found); err != nil || len(found.Items) == 0 {
		return err
	}
	parts, snippet := "snippet", integration.Object{"title": title}
	for _, name := range []string{"defaultLanguage", "description"} {
		if value, ok := found.Items[0].Snippet[name]; ok {
			snippet[name] = value
		}
	}
	playlist := integration.Object{"id": remote, "snippet": snippet}
	if localizations := found.Items[0].Localizations; len(localizations) > 0 {
		parts, playlist["localizations"] = "snippet,localizations", localizations
	}
	return y.call(ctx, http.MethodPut, "/playlists?part="+parts, playlist, nil)
}

// Delete removes a playlist.
func (y *Service) Delete(ctx context.Context, remote string) error {
	err := y.call(ctx, http.MethodDelete, "/playlists?id="+url.QueryEscape(remote), nil, nil)
	if reason(err) == "playlistNotFound" {
		err = nil // Already deleted on YouTube.
	}
	return err
}

// Find asks YouTube, as looking costs 1 unit of its daily allowance and adding costs 50.
func (y *Service) Find(ctx context.Context, remote string, i store.Item) (string, error) {
	entries, err := y.video(ctx, remote, i.Video())
	if err != nil || len(entries) == 0 {
		return "", err
	}
	return entries[0].Key, nil
}

func (y *Service) video(ctx context.Context, remote, video string) ([]store.Entry, error) {
	entries, err := y.read(ctx, "/playlistItems?part=contentDetails&maxResults=50&playlistId="+url.QueryEscape(remote)+"&videoId="+url.QueryEscape(video), 0)
	if why := reason(err); why == "videoNotFound" || why == "playlistNotFound" {
		err = nil
	}
	return entries, err
}

// Add puts a video in a playlist.
func (y *Service) Add(ctx context.Context, remote string, i store.Item) (string, error) {
	var added struct{ ID string }
	err := y.call(ctx, http.MethodPost, "/playlistItems?part=snippet", integration.Object{
		"snippet": integration.Object{"playlistId": remote, "resourceId": integration.Object{"kind": "youtube#video", "videoId": i.Video()}},
	}, &added)
	var status *integration.StatusError
	switch why := reason(err); {
	case why == "playlistContainsMaximumNumberOfVideos":
		err = fmt.Errorf("%w: %w", integration.ErrFull, err)
	case why == "videoAlreadyInPlaylist":
		return y.Find(ctx, remote, i)
	case why == "playlistNotFound":
		// The playlist is the trouble, not the video.
	case errors.As(err, &status) && (status.Code == http.StatusBadRequest || status.Code == http.StatusNotFound):
		err = fmt.Errorf("%w: %w", integration.ErrRefused, err)
	}
	return added.ID, err
}

// Remove takes out every copy of the video.
func (y *Service) Remove(ctx context.Context, remote, link string, keys []string) error {
	entries, err := y.video(ctx, remote, store.Item{URL: link}.Video())
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !slices.Contains(keys, e.Key) {
			keys = append(keys, e.Key)
		}
	}
	for _, key := range keys {
		if err := y.removeEntry(ctx, key); err != nil {
			return err
		}
	}
	return nil
}

func (y *Service) removeEntry(ctx context.Context, id string) error {
	err := y.call(ctx, http.MethodDelete, "/playlistItems?id="+url.QueryEscape(id), nil, nil)
	var status *integration.StatusError
	if errors.As(err, &status) && status.Code == http.StatusNotFound {
		err = nil // Already removed on YouTube.
	}
	return err
}
