package youtube

import (
	"cmp"
	"context"
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/maxexcloo/today/internal/store"
)

// subscriptions are when the account's were last read, and the channels Miniflux has yet to add.
type subscriptions struct {
	read, tried time.Time
	category    int64
	channels    []string
}

// SyncSubscriptions keeps a Miniflux category matching the account's subscriptions. Between
// readings it tries only the channels that failed.
func (y *Service) SyncSubscriptions(ctx context.Context) error {
	s := &y.subscribed
	var partial error
	if time.Since(s.read) > 59*time.Minute { // Hourly, as this is asked every ten minutes.
		category, channels, whole, err := y.readSubscriptions(ctx)
		if err != nil {
			return err
		}
		if !whole {
			partial = errors.New("only added channels to Miniflux, as YouTube gave only some of the subscriptions")
		}
		*s = subscriptions{read: time.Now(), category: category, channels: channels}
	} else if time.Since(s.tried) < retryEvery {
		return nil
	}
	s.tried = time.Now()
	var failed []string
	for _, channel := range s.channels {
		// A channel without a working feed must not hold up the rest.
		again, err := y.feeds.AddChannel(ctx, s.category, channel)
		if err == nil {
			continue
		}
		log.Printf("YouTube channel %s: %v", channel, err)
		if again {
			failed = append(failed, channel)
		}
	}
	s.channels = failed
	return cmp.Or(ctx.Err(), partial)
}

// readSubscriptions gives the category and the channels it lacks, after removing ones no longer
// subscribed to. When YouTube gave only some, whole is false and none are removed.
func (y *Service) readSubscriptions(ctx context.Context) (category int64, missing []string, whole bool, err error) {
	channels, total, unread := map[string]bool{}, 0, false
	var follows []store.Follow
	page := ""
	for range maxPages {
		var list struct {
			Items []struct {
				Snippet struct {
					ResourceID struct {
						ChannelID string `json:"channelId"`
					} `json:"resourceId"`
					Title string
				}
			}
			NextPageToken string `json:"nextPageToken"`
			PageInfo      struct {
				TotalResults int `json:"totalResults"`
			} `json:"pageInfo"`
		}
		if err := y.call(ctx, http.MethodGet, "/subscriptions?part=snippet&mine=true&maxResults=50&pageToken="+page, nil, &list); err != nil {
			return 0, nil, false, err
		}
		for _, i := range list.Items {
			channel := i.Snippet.ResourceID.ChannelID
			if channel == "" {
				unread = true
				continue
			}
			follows = append(follows, store.Follow{ID: channel, Title: i.Snippet.Title})
			channels[channel] = true
		}
		total = max(total, list.PageInfo.TotalResults)
		if page = list.NextPageToken; page == "" {
			break
		}
	}
	unread = unread || page != "" // There were too many pages.

	if len(channels) == 0 {
		return 0, nil, false, errors.New("kept the channels in Miniflux, as YouTube gave no subscriptions")
	}
	whole = !unread && len(channels) >= total
	if err := y.store.SetFollows(ctx, "youtube", follows, whole); err != nil {
		return 0, nil, false, err
	}

	category, missing, err = y.feeds.KeepChannels(ctx, channels, whole)
	return category, missing, whole, err
}
