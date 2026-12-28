package store

import (
	"net/url"
	"strconv"
	"strings"
)

const (
	// ChannelFeed is a channel's feed on YouTube, before its ID.
	ChannelFeed = "https://www.youtube.com/feeds/videos.xml?channel_id="
	// EpisodeURL is an episode's address, before its ID. It opens the app on a phone.
	EpisodeURL = "https://pca.st/episode/"
	// HackerNewsThread is a thread's address, before its ID.
	HackerNewsThread = "https://news.ycombinator.com/item?id="
	// PlaylistVideo starts the ID of an item that came from a YouTube playlist.
	PlaylistVideo = "video:"
	// QueueTitle is what the playlist behind Queue is called on YouTube.
	QueueTitle = "Today"
)

// VideoURL is a video's address on YouTube.
func VideoURL(id string) string { return "https://www.youtube.com/watch?v=" + id }

// Domain is the site an address is on, or "".
func Domain(address string) string {
	link, err := url.Parse(address)
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(link.Hostname(), "www.")
}

// ThreadID is the ID in a Hacker News thread's address, or "".
func ThreadID(address string) string {
	link, err := url.Parse(address)
	if err != nil || Domain(address) != "news.ycombinator.com" || link.Path != "/item" {
		return ""
	}
	id, err := strconv.ParseUint(link.Query().Get("id"), 10, 63)
	if err != nil {
		return ""
	}
	return strconv.FormatUint(id, 10)
}
