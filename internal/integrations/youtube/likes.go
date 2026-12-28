package youtube

import (
	"context"
	"errors"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/maxexcloo/today/internal/integration"
)

const likesPages = 10 // Of 50 likes, the first time.

// ratings are when YouTube was last asked about likes, and about the newest videos.
type ratings struct{ read, newest time.Time }

// ReadLikes takes in likes and dislikes of videos held here. The playlist of liked videos only says
// which to ask about, with those YouTube has rated before and, each hour, the newest, as dislikes
// are in no playlist.
func (y *Service) ReadLikes(ctx context.Context) error {
	r := &y.ratings
	if time.Since(r.read) < every {
		return nil
	}
	playlist, err := y.store.Setting(ctx, "youtube-likes")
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
		if err := y.call(ctx, http.MethodGet, "/channels?part=contentDetails&mine=true", nil, &found); err != nil {
			return err
		}
		if len(found.Items) == 0 || found.Items[0].ContentDetails.RelatedPlaylists.Likes == "" {
			return errors.New("YouTube gave no playlist of liked videos")
		}
		playlist = found.Items[0].ContentDetails.RelatedPlaylists.Likes
	}
	liked, err := y.read(ctx, "/playlistItems?part=snippet,contentDetails&maxResults=50&playlistId="+url.QueryEscape(playlist), pages)
	if err != nil {
		return err
	}
	var urls []string
	for _, e := range liked {
		urls = append(urls, e.URL)
	}
	var from time.Time
	newest := time.Since(r.newest) > 59*time.Minute
	if newest {
		from = time.Now().Add(-48 * time.Hour)
	}
	items, err := y.store.ToRate(ctx, urls, from)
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
		if err := y.call(ctx, http.MethodGet, "/videos/getRating?id="+url.QueryEscape(strings.Join(ids, ",")), nil, &found); err != nil {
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
	if _, err := y.store.Hear(ctx, "like", integration.Settles, values); err != nil {
		return err
	}
	r.read = time.Now()
	if newest {
		r.newest = r.read
	}
	return y.store.SetSetting(ctx, "youtube-likes", playlist)
}

// SendLikes rates videos on YouTube as they were here since it was last sent. It isn't asked again
// about one it won't rate.
func (y *Service) SendLikes(ctx context.Context) error {
	presses, err := y.store.Presses(ctx, "like")
	if err != nil {
		return err
	}
	for _, p := range presses {
		if !p.Held {
			rating := map[int]string{-1: "dislike", 0: "none", 1: "like"}[p.Value]
			err := y.call(ctx, http.MethodPost, "/videos/rate?id="+url.QueryEscape(p.Video)+"&rating="+rating, nil, nil)
			if slices.Contains([]string{"forbidden", "invalidRating", "notFound", "videoNotFound", "videoRatingDisabled"}, reason(err)) {
				log.Printf("Like: %v", err)
				if err := y.store.Drop(ctx, p); err != nil {
					return err
				}
				continue
			}
			if err != nil {
				return err
			}
		}
		if err := y.store.Told(ctx, p); err != nil {
			return err
		}
	}
	return nil
}
