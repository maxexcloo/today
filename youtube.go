package main

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"golang.org/x/oauth2"
)

const (
	channelFeed      = "https://www.youtube.com/feeds/videos.xml?channel_id="
	playlistTitle    = "Today"
	subscriptionsCat = "YouTube Subscriptions"
)

var youtubeAPI = "https://www.googleapis.com/youtube/v3"

type object map[string]any

type youtube struct {
	config *oauth2.Config
	kick   chan struct{}
	store  *store
}

func newYouTube(id, secret, public string, s *store) *youtube {
	return &youtube{
		config: &oauth2.Config{
			ClientID: id, ClientSecret: secret, RedirectURL: public + "/youtube/callback",
			Endpoint: oauth2.Endpoint{AuthURL: "https://accounts.google.com/o/oauth2/v2/auth", TokenURL: "https://oauth2.googleapis.com/token"},
			Scopes:   []string{"https://www.googleapis.com/auth/youtube"},
		},
		kick:  make(chan struct{}, 1),
		store: s,
	}
}

// sync asks for a sync soon; one already waiting covers it.
func (y *youtube) sync() {
	select {
	case y.kick <- struct{}{}:
	default:
	}
}

func (y *youtube) connected(ctx context.Context) bool {
	token, err := y.store.setting(ctx, "youtube-token")
	return err == nil && token != ""
}

func (y *youtube) connect(w http.ResponseWriter, r *http.Request) {
	state := rand.Text()
	http.SetCookie(w, &http.Cookie{
		Name: "youtube-state", Value: state, Path: "/youtube", MaxAge: 600, HttpOnly: true, SameSite: http.SameSiteLaxMode,
		Secure: strings.HasPrefix(y.config.RedirectURL, "https:"),
	})
	// Google returns a refresh token only when it asks for consent.
	http.Redirect(w, r, y.config.AuthCodeURL(state, oauth2.AccessTypeOffline, oauth2.ApprovalForce), http.StatusSeeOther)
}

func (y *youtube) callback(w http.ResponseWriter, r *http.Request) {
	state, err := r.Cookie("youtube-state")
	if err != nil || state.Value != r.FormValue("state") {
		http.Error(w, "That sign-in expired. Go back and connect YouTube again.", http.StatusBadRequest)
		return
	}
	token, err := y.config.Exchange(r.Context(), r.FormValue("code"))
	if err != nil {
		log.Printf("YouTube sign-in: %v", err)
		http.Error(w, "Google didn't complete the sign-in. Go back and try again.", http.StatusBadGateway)
		return
	}
	encoded, _ := json.Marshal(token)
	if err := y.store.setSetting(r.Context(), "youtube-token", string(encoded)); err != nil {
		fail(w, err)
		return
	}
	y.sync()
	http.Redirect(w, r, "/?source=youtube", http.StatusSeeOther)
}

func (a *app) syncYouTube(ctx context.Context) {
	var read time.Time
	var subscribed subscriptions
	for {
		if a.youtube.connected(ctx) {
			err := errors.Join(a.syncPlaylist(ctx), a.syncLists(ctx, "youtube", playlists{a}, &read))
			if a.miniflux != nil {
				err = errors.Join(err, a.syncSubscriptions(ctx, &subscribed))
			}
			var refused *oauth2.RetrieveError
			if errors.As(err, &refused) && refused.ErrorCode == "invalid_grant" {
				a.store.setSetting(ctx, "youtube-token", "") // The page offers to connect again.
			}
			if err != nil && ctx.Err() == nil {
				log.Printf("YouTube: %v", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-a.youtube.kick:
		case <-time.After(30 * time.Minute):
		}
	}
}

func (y *youtube) call(ctx context.Context, method, path string, body, into any) error {
	saved, err := y.store.setting(ctx, "youtube-token")
	if err != nil {
		return err
	}
	var token oauth2.Token
	if err := json.Unmarshal([]byte(saved), &token); err != nil {
		return err
	}
	content, err := request(ctx, y.config.Client(ctx, &token), method, youtubeAPI+path, nil, body)
	if reason(err) == "quotaExceeded" {
		// Everything waits for the next day's allowance, so this counts as YouTube being down
		// rather than as an answer about one video.
		return errors.New(err.Error())
	}
	if err != nil || into == nil {
		return err
	}
	return json.Unmarshal(content, into)
}

// reason is why YouTube refused a request, from https://developers.google.com/youtube/v3/docs/errors.
func reason(err error) string {
	var status *statusError
	var answer struct {
		Error struct{ Errors []struct{ Reason string } }
	}
	if !errors.As(err, &status) || json.Unmarshal(status.body, &answer) != nil || len(answer.Error.Errors) == 0 {
		return ""
	}
	return answer.Error.Errors[0].Reason
}

// syncPlaylist adds videos saved for later to the playlist and removes ones no longer saved.
func (a *app) syncPlaylist(ctx context.Context) error {
	// Pressing Later again tries a refused video again.
	if err := a.store.exec(ctx, `DELETE FROM refusals WHERE list_id = 0 AND url NOT IN (SELECT url FROM items WHERE watch = 'later')`); err != nil {
		return err
	}
	items, err := a.store.items(ctx, "(watch = 'later') != (playlist_item_id != '') AND (watch != 'later' OR url NOT IN (SELECT url FROM refusals WHERE list_id = 0))")
	if err != nil || len(items) == 0 {
		return err
	}
	// Removals go first, as they make room in a full playlist.
	slices.SortStableFunc(items, func(x, y item) int { return cmp.Compare(len(y.PlaylistItem), len(x.PlaylistItem)) })
	playlist, err := a.store.setting(ctx, "youtube-playlist")
	if err != nil {
		return err
	}
	var created struct{ ID string }
	if playlist == "" {
		if err := a.youtube.call(ctx, http.MethodPost, "/playlists?part=snippet,status", object{
			"snippet": object{"title": playlistTitle}, "status": object{"privacyStatus": "private"},
		}, &created); err != nil {
			return err
		}
		playlist = created.ID
		if err := a.store.setSetting(ctx, "youtube-playlist", playlist); err != nil {
			return err
		}
	}
	for _, i := range items {
		entry := ""
		var err error
		if i.Watch == "later" {
			if entry, err = (playlists{a}).add(ctx, playlist, i); errors.Is(err, errRefused) {
				log.Printf("Later: %v", err)
				if err := a.store.refuse(ctx, 0, i.URL, err); err != nil {
					return err
				}
				continue
			}
		} else {
			err = a.youtube.removeEntry(ctx, i.PlaylistItem)
		}
		if err != nil {
			return err
		}
		if err := a.store.exec(ctx, `UPDATE items SET playlist_item_id = ? WHERE id = ?`, entry, i.ID); err != nil {
			return err
		}
	}
	return nil
}

// playlists are the reader's YouTube playlists, except the one behind Later. An entry's key is its
// ID in the playlist, which can hold a video twice.
type playlists struct{ *app }

func (p playlists) lists(ctx context.Context) ([]list, error) {
	later, err := p.store.setting(ctx, "youtube-playlist")
	if err != nil {
		return nil, err
	}
	var lists []list
	for page := ""; ; {
		var found struct {
			Items []struct {
				ID             string
				ContentDetails struct{ ItemCount int }
				Snippet        struct{ Title string }
			}
			NextPageToken string
		}
		if err := p.youtube.call(ctx, http.MethodGet, "/playlists?part=snippet,contentDetails&mine=true&maxResults=50&pageToken="+url.QueryEscape(page), nil, &found); err != nil {
			return nil, err
		}
		for _, i := range found.Items {
			if i.ID != later {
				lists = append(lists, list{Remote: i.ID, Title: i.Snippet.Title, Size: i.ContentDetails.ItemCount, Editable: true, Owned: true})
			}
		}
		if page = found.NextPageToken; page == "" {
			return lists, nil
		}
	}
}

func (p playlists) entries(ctx context.Context, remote string) ([]entry, error) {
	return p.read(ctx, "/playlistItems?part=snippet,contentDetails&maxResults=50&playlistId="+url.QueryEscape(remote))
}

func (p playlists) read(ctx context.Context, path string) ([]entry, error) {
	var entries []entry
	for page := ""; ; {
		var found struct {
			Items []struct {
				ID             string
				ContentDetails struct {
					VideoID          string
					VideoPublishedAt time.Time
				}
				Snippet struct {
					PublishedAt                   time.Time
					Title, VideoOwnerChannelTitle string
				}
			}
			NextPageToken string
		}
		if err := p.youtube.call(ctx, http.MethodGet, path+"&pageToken="+url.QueryEscape(page), nil, &found); err != nil {
			return nil, err
		}
		for _, i := range found.Items {
			at := i.ContentDetails.VideoPublishedAt
			if at.IsZero() { // The video is private or deleted.
				at = i.Snippet.PublishedAt
			}
			entries = append(entries, entry{
				Key: i.ID, URL: "https://www.youtube.com/watch?v=" + i.ContentDetails.VideoID, Title: i.Snippet.Title, Section: i.Snippet.VideoOwnerChannelTitle, At: at,
			})
		}
		if page = found.NextPageToken; page == "" {
			return entries, nil
		}
	}
}

func (p playlists) create(ctx context.Context, title string) (string, error) {
	var made struct{ ID string }
	err := p.youtube.call(ctx, http.MethodPost, "/playlists?part=snippet,status", object{
		"snippet": object{"title": title}, "status": object{"privacyStatus": "private"},
	}, &made)
	return made.ID, err
}

// rename sends back the playlist's other details too, as YouTube clears any left out.
func (p playlists) rename(ctx context.Context, remote, title string) error {
	var found struct {
		Items []struct{ Localizations, Snippet object }
	}
	if err := p.youtube.call(ctx, http.MethodGet, "/playlists?part=snippet,localizations&id="+url.QueryEscape(remote), nil, &found); err != nil || len(found.Items) == 0 {
		return err
	}
	parts, snippet := "snippet", object{"title": title}
	for _, name := range []string{"defaultLanguage", "description"} {
		if value, ok := found.Items[0].Snippet[name]; ok {
			snippet[name] = value
		}
	}
	playlist := object{"id": remote, "snippet": snippet}
	if localizations := found.Items[0].Localizations; len(localizations) > 0 {
		parts, playlist["localizations"] = "snippet,localizations", localizations
	}
	return p.youtube.call(ctx, http.MethodPut, "/playlists?part="+parts, playlist, nil)
}

// find asks YouTube, as looking costs 1 unit of its daily allowance and adding costs 50.
func (p playlists) find(ctx context.Context, remote string, i item) (string, error) {
	entries, err := p.video(ctx, remote, i.Video())
	if err != nil || len(entries) == 0 {
		return "", err
	}
	return entries[0].Key, nil
}

func (p playlists) video(ctx context.Context, remote, video string) ([]entry, error) {
	entries, err := p.read(ctx, "/playlistItems?part=contentDetails&maxResults=50&playlistId="+url.QueryEscape(remote)+"&videoId="+url.QueryEscape(video))
	if reason(err) == "videoNotFound" {
		err = nil
	}
	return entries, err
}

func (p playlists) add(ctx context.Context, remote string, i item) (string, error) {
	var added struct{ ID string }
	err := p.youtube.call(ctx, http.MethodPost, "/playlistItems?part=snippet", object{
		"snippet": object{"playlistId": remote, "resourceId": object{"kind": "youtube#video", "videoId": i.Video()}},
	}, &added)
	var status *statusError
	switch why := reason(err); {
	case why == "playlistContainsMaximumNumberOfVideos":
		err = fmt.Errorf("%w: %w", errFull, err)
	case why == "videoAlreadyInPlaylist":
		return p.find(ctx, remote, i)
	case why == "playlistNotFound":
		// The playlist is the trouble, not the video.
	case errors.As(err, &status) && (status.code == http.StatusBadRequest || status.code == http.StatusNotFound):
		err = fmt.Errorf("%w: %w", errRefused, err)
	}
	return added.ID, err
}

// remove takes out every copy of the video.
func (p playlists) remove(ctx context.Context, remote, link string, keys []string) error {
	entries, err := p.video(ctx, remote, item{URL: link}.Video())
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !slices.Contains(keys, e.Key) {
			keys = append(keys, e.Key)
		}
	}
	for _, key := range keys {
		if err := p.youtube.removeEntry(ctx, key); err != nil {
			return err
		}
	}
	return nil
}

func (y *youtube) removeEntry(ctx context.Context, id string) error {
	err := y.call(ctx, http.MethodDelete, "/playlistItems?id="+url.QueryEscape(id), nil, nil)
	var status *statusError
	if errors.As(err, &status) && status.code == http.StatusNotFound {
		err = nil // Already removed on YouTube.
	}
	return err
}

// subscriptions are when the account's were last read, and the channels Miniflux has yet to add.
type subscriptions struct {
	read, tried time.Time
	category    int64
	channels    []string
}

// syncSubscriptions keeps a Miniflux category matching the account's subscriptions. Between
// readings it tries only the channels that failed.
func (a *app) syncSubscriptions(ctx context.Context, s *subscriptions) error {
	if time.Since(s.read) > 6*time.Hour {
		category, channels, err := a.readSubscriptions(ctx)
		if err != nil {
			return err
		}
		*s = subscriptions{read: time.Now(), category: category, channels: channels}
	} else if time.Since(s.tried) < listsEvery {
		return nil
	}
	s.tried = time.Now()
	var failed []string
	for _, channel := range s.channels {
		// A channel without a working feed must not hold up the rest.
		err := a.miniflux.call(ctx, http.MethodPost, "/feeds", map[string]any{"category_id": s.category, "feed_url": channelFeed + channel}, nil)
		if err == nil {
			continue
		}
		log.Printf("YouTube channel %s: %v", channel, err)
		// Miniflux answers 400 for a feed it won't take, and passes on YouTube not having the channel.
		var status *statusError
		if !errors.As(err, &status) || status.code != http.StatusBadRequest && !strings.Contains(status.message, "resource not found") {
			failed = append(failed, channel)
		}
	}
	s.channels = failed
	return ctx.Err()
}

// readSubscriptions gives the category and the channels it lacks, after removing ones no longer
// subscribed to.
func (a *app) readSubscriptions(ctx context.Context) (int64, []string, error) {
	channels := map[string]bool{}
	for page := ""; ; {
		var list struct {
			Items []struct {
				Snippet struct {
					ResourceID struct {
						ChannelID string `json:"channelId"`
					} `json:"resourceId"`
				}
			}
			NextPageToken string `json:"nextPageToken"`
		}
		if err := a.youtube.call(ctx, http.MethodGet, "/subscriptions?part=snippet&mine=true&maxResults=50&pageToken="+page, nil, &list); err != nil {
			return 0, nil, err
		}
		for _, i := range list.Items {
			channels[i.Snippet.ResourceID.ChannelID] = true
		}
		if page = list.NextPageToken; page == "" {
			break
		}
	}

	type category struct {
		ID    int64
		Title string
	}
	var categories []category
	if err := a.miniflux.call(ctx, http.MethodGet, "/categories", nil, &categories); err != nil {
		return 0, nil, err
	}
	var owned category
	for _, c := range categories {
		if c.Title == subscriptionsCat {
			owned = c
		}
	}
	if owned.ID == 0 {
		if err := a.miniflux.call(ctx, http.MethodPost, "/categories", map[string]string{"title": subscriptionsCat}, &owned); err != nil {
			return 0, nil, err
		}
	}

	var feeds []struct {
		ID       int64
		FeedURL  string `json:"feed_url"`
		Category category
	}
	if err := a.miniflux.call(ctx, http.MethodGet, "/feeds", nil, &feeds); err != nil {
		return 0, nil, err
	}
	for _, feed := range feeds {
		channel, ok := strings.CutPrefix(feed.FeedURL, channelFeed)
		if !ok {
			continue
		}
		if channels[channel] {
			delete(channels, channel)
		} else if feed.Category.ID == owned.ID {
			if err := a.miniflux.call(ctx, http.MethodDelete, "/feeds/"+itoa(feed.ID), nil, nil); err != nil {
				return 0, nil, err
			}
		}
	}
	return owned.ID, slices.Collect(maps.Keys(channels)), nil
}
