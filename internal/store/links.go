package store

import (
	"net/url"
	"slices"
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
	// QueueTitle is what the page of videos queued here is called.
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

// IsRedditPost is whether an address is on Reddit, or a post's on a Redlib, whose posts have the same paths.
func IsRedditPost(address string) bool {
	link, err := url.Parse(address)
	if err != nil {
		return false
	}
	site := "." + link.Hostname()
	parts := strings.Split(link.Path, "/")
	return strings.HasSuffix(site, ".reddit.com") || strings.HasSuffix(site, ".redd.it") || len(parts) > 4 && parts[1] == "r" && parts[3] == "comments"
}

// postID is the ID in the address of a post on Reddit, or on a Redlib, or "".
func postID(address string) string {
	link, err := url.Parse(address)
	if err != nil || !IsRedditPost(address) {
		return ""
	}
	parts := strings.Split(link.Path, "/")
	if link.Hostname() == "redd.it" && len(parts) > 1 {
		return strings.ToLower(parts[1])
	}
	if n := slices.Index(parts, "comments"); n > 0 && n+1 < len(parts) {
		return strings.ToLower(parts[n+1])
	}
	return ""
}

// pageOf is an address in the one form shared by every other that opens the same thread, post or video.
func pageOf(address string) string {
	if id := ThreadID(address); id != "" {
		return HackerNewsThread + id
	}
	if id := (Item{URL: address}).Video(); id != "" {
		return VideoURL(id)
	}
	if id := postID(address); id != "" {
		return "https://redd.it/" + id
	}
	return strings.TrimSuffix(address, "/") // Karakeep takes one with and without it as the same.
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
