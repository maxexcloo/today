package miniflux

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
)

const subscriptions = "YouTube Subscriptions" // The category whose channels are YouTube's.

// channel is the ID of the channel whose YouTube feed the entry is from, or "".
func (e feedEntry) channel() string {
	if channel, ok := strings.CutPrefix(e.Feed.FeedURL, store.ChannelFeed); ok {
		return channel
	}
	return ""
}

// readChannels takes in the channels Miniflux has feeds of. The videos held from before their channels
// were kept get theirs from their entries, once, and any with no entry left from the one channel with
// the title they were stored with.
func (m *Service) readChannels(ctx context.Context) error {
	var feeds []struct {
		FeedURL string `json:"feed_url"`
		Title   string
	}
	if err := m.call(ctx, http.MethodGet, "/feeds", nil, &feeds); err != nil {
		return err
	}
	var channels []store.Follow
	for _, f := range feeds {
		if channel, ok := strings.CutPrefix(f.FeedURL, store.ChannelFeed); ok && channel != "" {
			channels = append(channels, store.Follow{ID: channel, Title: f.Title})
		}
	}
	if err := m.store.SetFollows(ctx, "miniflux", channels, true); err != nil {
		return err
	}
	if err := m.readOldEntries(ctx); err != nil {
		return err
	}
	return m.store.MatchChannels(ctx)
}

// readOldEntries goes over the entries that were read before their channels were kept.
func (m *Service) readOldEntries(ctx context.Context) error {
	const done = "done"
	for {
		last, err := m.store.Setting(ctx, "miniflux-channels")
		if err != nil || last == done {
			return err
		}
		read, err := m.store.Setting(ctx, "miniflux-entry")
		if err != nil {
			return err
		}
		var entries []feedEntry
		if read != "" {
			if entries, err = m.entries(ctx, "order=id&direction=asc&limit=200&after_entry_id="+cmp.Or(last, "0")); err != nil {
				return err
			}
		}
		channels := map[string]string{}
		last = done
		for _, e := range entries {
			last = itoa(e.ID)
			if channel := e.channel(); channel != "" {
				channels[e.URL] = channel
			}
		}
		if err := cmp.Or(m.store.SetChannels(ctx, channels), m.store.SetSetting(ctx, "miniflux-channels", last)); err != nil {
			return err
		}
	}
}

// KeepChannels removes channels from the category of YouTube's that are no longer subscribed to there, when the
// subscriptions are whole. It gives the category, made first if there is none, and the channels that Miniflux has no
// feed of.
func (m *Service) KeepChannels(ctx context.Context, subscribed map[string]bool, whole bool) (category int64, missing []string, err error) {
	type group struct {
		ID    int64
		Title string
	}
	var categories []group
	if err := m.call(ctx, http.MethodGet, "/categories", nil, &categories); err != nil {
		return 0, nil, err
	}
	var owned group
	for _, c := range categories {
		if c.Title == subscriptions {
			owned = c
		}
	}
	if owned.ID == 0 {
		if err := m.call(ctx, http.MethodPost, "/categories", map[string]string{"title": subscriptions}, &owned); err != nil {
			return 0, nil, err
		}
	}

	var feeds []struct {
		ID       int64
		FeedURL  string `json:"feed_url"`
		Category group
	}
	if err := m.call(ctx, http.MethodGet, "/feeds", nil, &feeds); err != nil {
		return 0, nil, err
	}
	lacking := maps.Clone(subscribed)
	for _, feed := range feeds {
		channel, ok := strings.CutPrefix(feed.FeedURL, store.ChannelFeed)
		if !ok {
			continue
		}
		if lacking[channel] {
			delete(lacking, channel)
		} else if whole && feed.Category.ID == owned.ID {
			if err := m.call(ctx, http.MethodDelete, "/feeds/"+itoa(feed.ID), nil, nil); err != nil {
				return 0, nil, err
			}
		}
	}
	return owned.ID, slices.Collect(maps.Keys(lacking)), nil
}

// AddChannel adds a channel's feed to a category. Again is false when Miniflux would refuse it every time: it
// answers 400 for a feed it won't take, and passes on YouTube not having the channel.
func (m *Service) AddChannel(ctx context.Context, category int64, channel string) (again bool, err error) {
	err = m.call(ctx, http.MethodPost, "/feeds", map[string]any{"category_id": category, "feed_url": store.ChannelFeed + channel}, nil)
	var status *integration.StatusError
	refused := errors.As(err, &status) && (status.Code == http.StatusBadRequest || strings.Contains(status.Message, "resource not found"))
	return err != nil && !refused, err
}
