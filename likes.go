package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// ratings are when YouTube was last asked about likes, and about the newest videos.
type ratings struct{ read, newest time.Time }

// readLikes takes in likes and dislikes of videos held here. The playlist of liked videos only says
// which to ask about, with those YouTube has rated before and, each hour, the newest, as dislikes
// are in no playlist.
func (a *app) readLikes(ctx context.Context, r *ratings) error {
	if time.Since(r.read) < readEvery["youtube"] {
		return nil
	}
	playlist, err := a.store.setting(ctx, "youtube-likes")
	if err != nil {
		return err
	}
	pages := 1
	if playlist == "" {
		pages = likesPages
		var found struct {
			Items []struct {
				ContentDetails struct{ RelatedPlaylists struct{ Likes string } }
			}
		}
		if err := a.youtube.call(ctx, http.MethodGet, "/channels?part=contentDetails&mine=true", nil, &found); err != nil {
			return err
		}
		if len(found.Items) == 0 || found.Items[0].ContentDetails.RelatedPlaylists.Likes == "" {
			return errors.New("YouTube gave no playlist of liked videos")
		}
		playlist = found.Items[0].ContentDetails.RelatedPlaylists.Likes
	}
	liked, err := playlists{a}.read(ctx, "/playlistItems?part=snippet,contentDetails&maxResults=50&playlistId="+url.QueryEscape(playlist), pages)
	if err != nil {
		return err
	}
	var urls []string
	for _, e := range liked {
		urls = append(urls, e.URL)
	}
	encoded, err := json.Marshal(urls)
	if err != nil {
		return err
	}
	where, args := `source = 'youtube' AND (url IN (SELECT value FROM json_each(?)) AND id NOT IN (SELECT item_id FROM synced WHERE kind = 'like' AND value = 1)
		OR id IN (SELECT id FROM items JOIN synced ON item_id = id WHERE kind = 'like' AND value != 0 ORDER BY at DESC LIMIT 50)`, []any{string(encoded)}
	newest := time.Since(r.newest) > 59*time.Minute
	if newest {
		where += ` OR id IN (SELECT id FROM items WHERE source = 'youtube' AND at > ? ORDER BY at DESC LIMIT 150)`
		args = append(args, time.Now().Add(-48*time.Hour).Unix())
	}
	items, err := a.store.items(ctx, where+`)`, args...)
	if err != nil {
		return err
	}
	holders := map[string][]int64{}
	var videos []string
	for _, i := range items {
		video := i.Video()
		if holders[video] == nil {
			videos = append(videos, video)
		}
		holders[video] = append(holders[video], i.ID)
	}
	values := map[int64]int{}
	for ids := range slices.Chunk(videos, 50) {
		var found struct {
			Items []struct{ VideoID, Rating string }
		}
		if err := a.youtube.call(ctx, http.MethodGet, "/videos/getRating?id="+url.QueryEscape(strings.Join(ids, ",")), nil, &found); err != nil {
			return err
		}
		for _, i := range found.Items {
			if value, ok := map[string]int{"dislike": -1, "like": 1, "none": 0}[i.Rating]; ok {
				for _, id := range holders[i.VideoID] {
					values[id] = value
				}
			}
		}
	}
	if _, err := a.store.hear(ctx, "like", settles, values); err != nil {
		return err
	}
	r.read = time.Now()
	if newest {
		r.newest = r.read
	}
	return a.store.setSetting(ctx, "youtube-likes", playlist)
}

// sendLikes rates videos on YouTube as they were here since it was last sent. It isn't asked again
// about one it won't rate.
func (a *app) sendLikes(ctx context.Context) error {
	presses, err := a.store.presses(ctx, "like")
	if err != nil {
		return err
	}
	for _, p := range presses {
		if !p.Held {
			rating := map[int]string{-1: "dislike", 0: "none", 1: "like"}[p.Value]
			err := a.youtube.call(ctx, http.MethodPost, "/videos/rate?id="+url.QueryEscape(p.Video)+"&rating="+rating, nil, nil)
			if slices.Contains([]string{"forbidden", "invalidRating", "notFound", "videoNotFound", "videoRatingDisabled"}, reason(err)) {
				log.Printf("Like: %v", err)
				if err := a.store.exec(ctx, `DELETE FROM unsent WHERE number = ?`, p.Number); err != nil {
					return err
				}
				continue
			}
			if err != nil {
				return err
			}
		}
		if err := a.store.told(ctx, p); err != nil {
			return err
		}
	}
	return nil
}
