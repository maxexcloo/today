package youtube

import (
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
	if time.Since(s.read) > 59*time.Minute { // Hourly, as this is asked every ten minutes.
		category, channels, err := y.readSubscriptions(ctx)
		if err != nil {
			return err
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
	return ctx.Err()
}

// readSubscriptions gives the category and the channels it lacks, after removing ones no longer
// subscribed to.
func (y *Service) readSubscriptions(ctx context.Context) (int64, []string, error) {
	channels := map[string]bool{}
	var follows []store.Follow
	for page := ""; ; {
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
		}
		if err := y.call(ctx, http.MethodGet, "/subscriptions?part=snippet&mine=true&maxResults=50&pageToken="+page, nil, &list); err != nil {
			return 0, nil, err
		}
		for _, i := range list.Items {
			if channel := i.Snippet.ResourceID.ChannelID; channel != "" {
				follows = append(follows, store.Follow{ID: channel, Title: i.Snippet.Title})
			}
			channels[i.Snippet.ResourceID.ChannelID] = true
		}
		if page = list.NextPageToken; page == "" {
			break
		}
	}

	if len(channels) == 0 {
		return 0, nil, errors.New("kept the channels in Miniflux, as YouTube gave no subscriptions")
	}
	if err := y.store.SetFollows(ctx, "youtube", follows, !channels[""]); err != nil {
		return 0, nil, err
	}

	return y.feeds.KeepChannels(ctx, channels)
}
