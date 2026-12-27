package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/html"
	"golang.org/x/sync/errgroup"
)

// request sends body as JSON when there is one and returns the response's body.
func request(ctx context.Context, client *http.Client, method, address string, header http.Header, body any) ([]byte, error) {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, address, reader)
	if err != nil {
		return nil, err
	}
	if header != nil {
		req.Header = header.Clone()
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	content, err := io.ReadAll(io.LimitReader(res.Body, 32<<20))
	if err != nil {
		return nil, err
	}
	if res.StatusCode >= 300 {
		return nil, &statusError{res.StatusCode, fmt.Sprintf("%s %s: %s: %.300s", method, req.URL.Path, res.Status, content)}
	}
	return content, nil
}

type statusError struct {
	code    int
	message string
}

func (e *statusError) Error() string { return e.message }

func getJSON(ctx context.Context, client *http.Client, address string, into any) error {
	content, err := request(ctx, client, http.MethodGet, address, nil, nil)
	if err != nil {
		return err
	}
	return json.Unmarshal(content, into)
}

// updateHackerNews saves the front page and refreshes the last two days' stories.
func (a *app) updateHackerNews(ctx context.Context) error {
	const api = "https://hacker-news.firebaseio.com/v0"
	var front []int64
	if err := getJSON(ctx, a.client, api+"/topstories.json", &front); err != nil {
		return err
	}
	ids := map[string]bool{}
	for _, id := range front[:min(30, len(front))] {
		ids[strconv.FormatInt(id, 10)] = true
	}
	if time.Now().Minute() < 5 {
		recent, err := a.store.items(ctx, "source = 'hn' AND at > ?", time.Now().Add(-48*time.Hour).Unix())
		if err != nil {
			return err
		}
		for _, i := range recent {
			ids[i.ExternalID] = true
		}
	}
	group, ctx := errgroup.WithContext(ctx)
	group.SetLimit(6)
	for id := range ids {
		group.Go(func() error {
			var story struct {
				Deleted, Dead bool
				Descendants   int
				Score         int
				Title, URL    string
			}
			if err := getJSON(ctx, a.client, api+"/item/"+id+".json", &story); err != nil {
				return err
			}
			if story.Deleted || story.Dead || story.Title == "" {
				return nil
			}
			discussion := "https://news.ycombinator.com/item?id=" + id
			if story.URL == "" {
				story.URL = discussion
			}
			return a.store.save(ctx, item{
				Source: "hn", ExternalID: id, Title: story.Title, URL: story.URL, DiscussionURL: discussion,
				Points: story.Score, Comments: story.Descendants, At: time.Now(),
			})
		})
	}
	return group.Wait()
}

type redlib struct {
	client      *http.Client
	public, url string
}

func (r redlib) page(ctx context.Context, path string) (*html.Node, error) {
	content, err := request(ctx, r.client, http.MethodGet, r.url+path, nil, nil)
	if err != nil {
		return nil, err
	}
	return html.Parse(bytes.NewReader(content))
}

// updateReddit saves the day's top posts from the subreddits Redlib follows by default. A listing
// holds 25 posts, so small groups keep busy subreddits from crowding out quiet ones.
func (a *app) updateReddit(ctx context.Context) error {
	home, err := a.redlib.page(ctx, "/")
	if err != nil {
		return err
	}
	var subreddits []string
	if feeds := find(home, func(n *html.Node) bool { return attribute(n, "id") == "feed_list" }); feeds != nil {
		for link := range matches(feeds, func(n *html.Node) bool { return n.Data == "a" }) {
			if name, ok := strings.CutPrefix(attribute(link, "href"), "/r/"); ok {
				subreddits = append(subreddits, name)
			}
		}
	}
	if len(subreddits) == 0 {
		return fmt.Errorf("Redlib lists no subreddits")
	}
	const size = 6
	var failed error
	for start := 0; start < len(subreddits); start += size {
		if start > 0 && !wait(ctx, 3*time.Second) {
			return ctx.Err()
		}
		group := strings.Join(subreddits[start:min(start+size, len(subreddits))], "+")
		page, err := a.redlib.page(ctx, "/r/"+group+"/top?t=day")
		if err != nil {
			failed = err
			continue
		}
		if err := a.store.save(ctx, a.redlib.posts(page)...); err != nil {
			return err
		}
	}
	return failed
}

const redlibTime = "Jan 02 2006, 15:04:05 MST"

func (r redlib) posts(page *html.Node) []item {
	var items []item
	for post := range matches(page, class("post")) {
		comments := find(post, class("post_comments"))
		title := find(post, class("post_title"))
		if comments == nil || title == nil {
			continue
		}
		discussion := attribute(comments, "href")
		i := item{
			Source: "reddit", ExternalID: attribute(post, "id"), DiscussionURL: r.public + discussion, URL: r.public + discussion,
			Section:  strings.TrimPrefix(text(find(post, class("post_subreddit"))), "r/"),
			Points:   number(attribute(find(post, class("post_score")), "title")),
			Comments: number(attribute(comments, "title")),
		}
		for link := range matches(title, func(n *html.Node) bool { return n.Data == "a" }) {
			i.Title = text(link) // The last link; flair comes first.
		}
		if link := attribute(find(post, class("post_thumbnail")), "href"); strings.HasPrefix(link, "http") {
			i.URL = link
		}
		at, err := time.Parse(redlibTime, attribute(find(post, class("created")), "title"))
		if err != nil || i.Title == "" {
			continue
		}
		i.At = at
		i.Picture, i.Small = r.picture(post)
		items = append(items, i)
	}
	return items
}

// picture is the address of a post's picture or video still, and whether it is only a thumbnail.
// Posts marked NSFW or spoiler, and pictures Redlib doesn't serve itself, have none.
func (r redlib) picture(post *html.Node) (address string, small bool) {
	if title := find(post, class("post_title")); find(title, class("nsfw")) != nil || find(title, class("spoiler")) != nil {
		return "", false
	}
	media := find(post, class("post_media_content"))
	if media == nil {
		media, small = find(post, class("post_thumbnail")), true
	}
	path := attribute(find(media, func(n *html.Node) bool { return n.Data == "img" }), "src")
	if video := find(media, func(n *html.Node) bool { return n.Data == "video" }); video != nil {
		path = attribute(video, "poster")
	}
	if !strings.HasPrefix(path, "/") {
		return "", false
	}
	return r.public + path, small
}

// number reads the leading digits of a count such as "418 comments"; hidden scores are 0.
func number(s string) int {
	first, _, _ := strings.Cut(strings.TrimSpace(s), " ")
	n, _ := strconv.Atoi(first)
	return n
}

type miniflux struct {
	client   *http.Client
	key, url string
}

func (m *miniflux) call(ctx context.Context, method, path string, body, into any) error {
	content, err := request(ctx, m.client, method, m.url+"/v1"+path, http.Header{"X-Auth-Token": {m.key}}, body)
	if err != nil || into == nil {
		return err
	}
	return json.Unmarshal(content, into)
}

// updateFeeds saves Miniflux's entries added since the last one held.
func (a *app) updateFeeds(ctx context.Context) error {
	for {
		last, err := a.store.setting(ctx, "miniflux-entry")
		if err != nil {
			return err
		}
		if last == "" {
			last = "0"
		}
		var page struct {
			Entries []struct {
				ID          int64
				CommentsURL string    `json:"comments_url"`
				PublishedAt time.Time `json:"published_at"`
				Title, URL  string
				Feed        struct{ Title string }
			}
		}
		if err := a.miniflux.call(ctx, http.MethodGet, "/entries?order=id&direction=asc&limit=200&after_entry_id="+last, nil, &page); err != nil {
			return err
		}
		if len(page.Entries) == 0 {
			return nil
		}
		var items []item
		for _, e := range page.Entries {
			last = strconv.FormatInt(e.ID, 10)
			if strings.Contains(e.URL, "youtube.com/shorts/") {
				continue
			}
			i := item{
				Source: "feed", ExternalID: last, Title: e.Title, URL: e.URL,
				DiscussionURL: e.CommentsURL, Section: e.Feed.Title, At: e.PublishedAt,
			}
			if i.Video() != "" {
				i.Source = "youtube"
			}
			items = append(items, i)
		}
		if err := a.store.save(ctx, items...); err != nil {
			return err
		}
		if err := a.store.setSetting(ctx, "miniflux-entry", last); err != nil {
			return err
		}
	}
}

// Image is the picture to show with an item, if there is one.
func (i item) Image() string {
	if video := i.Video(); i.Source == "youtube" && video != "" {
		return "https://i.ytimg.com/vi/" + url.PathEscape(video) + "/mqdefault.jpg"
	}
	return i.Picture
}

// Video is the YouTube video an item links to, if it does.
func (i item) Video() string {
	link, err := url.Parse(i.URL)
	if err != nil {
		return ""
	}
	switch strings.TrimPrefix(strings.TrimPrefix(link.Hostname(), "www."), "m.") {
	case "youtu.be":
		return strings.Trim(link.Path, "/")
	case "youtube.com":
		if short, ok := strings.CutPrefix(link.Path, "/shorts/"); ok {
			return short
		}
		return link.Query().Get("v")
	}
	return ""
}
