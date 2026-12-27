package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/oauth2"
)

const (
	channelFeed      = "https://www.youtube.com/feeds/videos.xml?channel_id="
	playlistTitle    = "Today"
	subscriptionsCat = "YouTube Subscriptions"
	youtubeAPI       = "https://www.googleapis.com/youtube/v3"
)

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
	var subscriptions time.Time
	for {
		if a.youtube.connected(ctx) {
			err := a.syncPlaylist(ctx)
			if err == nil && a.miniflux != nil && time.Since(subscriptions) > 6*time.Hour {
				if err = a.syncSubscriptions(ctx); err == nil {
					subscriptions = time.Now()
				}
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
	if err != nil || into == nil {
		return err
	}
	return json.Unmarshal(content, into)
}

// syncPlaylist adds videos saved for later to the playlist and removes ones no longer saved.
func (a *app) syncPlaylist(ctx context.Context) error {
	items, err := a.store.items(ctx, "(watch = 'later') != (playlist_item_id != '')")
	if err != nil || len(items) == 0 {
		return err
	}
	playlist, err := a.store.setting(ctx, "youtube-playlist")
	if err != nil {
		return err
	}
	type object map[string]any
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
			err = a.youtube.call(ctx, http.MethodPost, "/playlistItems?part=snippet", object{
				"snippet": object{"playlistId": playlist, "resourceId": object{"kind": "youtube#video", "videoId": i.Video()}},
			}, &created)
			entry = created.ID
		} else {
			err = a.youtube.call(ctx, http.MethodDelete, "/playlistItems?id="+url.QueryEscape(i.PlaylistItem), nil, nil)
			var status *statusError
			if errors.As(err, &status) && status.code == http.StatusNotFound {
				err = nil // Already removed on YouTube.
			}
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

// syncSubscriptions keeps a Miniflux category matching the account's subscriptions.
func (a *app) syncSubscriptions(ctx context.Context) error {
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
			return err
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
		return err
	}
	var owned category
	for _, c := range categories {
		if c.Title == subscriptionsCat {
			owned = c
		}
	}
	if owned.ID == 0 {
		if err := a.miniflux.call(ctx, http.MethodPost, "/categories", map[string]string{"title": subscriptionsCat}, &owned); err != nil {
			return err
		}
	}

	var feeds []struct {
		ID       int64
		FeedURL  string `json:"feed_url"`
		Category category
	}
	if err := a.miniflux.call(ctx, http.MethodGet, "/feeds", nil, &feeds); err != nil {
		return err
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
				return err
			}
		}
	}
	for channel := range channels {
		// A channel without a working feed must not hold up the rest.
		if err := a.miniflux.call(ctx, http.MethodPost, "/feeds", map[string]any{"category_id": owned.ID, "feed_url": channelFeed + channel}, nil); err != nil {
			log.Printf("YouTube channel %s: %v", channel, err)
		}
	}
	return ctx.Err()
}
