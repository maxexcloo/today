package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"slices"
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
		return nil, &statusError{res.StatusCode, fmt.Sprintf("%s %s: %s: %.300s", method, req.URL.Path, res.Status, content), content, res.Header}
	}
	return content, nil
}

type statusError struct {
	code    int
	message string
	body    []byte
	header  http.Header
}

func (e *statusError) Error() string { return e.message }

func getJSON(ctx context.Context, client *http.Client, address string, into any) error {
	content, err := request(ctx, client, http.MethodGet, address, nil, nil)
	if err != nil {
		return err
	}
	return json.Unmarshal(content, into)
}

const (
	hackerNewsAPI    = "https://hacker-news.firebaseio.com/v0"
	hackerNewsThread = "https://news.ycombinator.com/item?id="
)

// updateHackerNews saves the front page and refreshes the last two days' stories.
func (a *app) updateHackerNews(ctx context.Context) error {
	var front []int64
	if err := getJSON(ctx, a.client, hackerNewsAPI+"/topstories.json", &front); err != nil {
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
			story, err := a.hackerNewsStory(ctx, id)
			if err != nil || story.Title == "" {
				return err
			}
			story.At = time.Now()
			return a.store.save(ctx, story)
		})
	}
	return group.Wait()
}

// hackerNewsStory is a story dated when it was posted, or an empty item if the ID isn't one's.
func (a *app) hackerNewsStory(ctx context.Context, id string) (item, error) {
	var story struct {
		Deleted, Dead bool
		Descendants   int
		Score         int
		Time          int64
		Title, URL    string
	}
	if err := getJSON(ctx, a.client, hackerNewsAPI+"/item/"+id+".json", &story); err != nil {
		return item{}, err
	}
	if story.Deleted || story.Dead || story.Title == "" {
		return item{}, nil
	}
	return item{
		Source: "hn", ExternalID: id, Title: story.Title, URL: cmp.Or(story.URL, hackerNewsThread+id), DiscussionURL: hackerNewsThread + id,
		Points: story.Score, Comments: story.Descendants, At: time.Unix(story.Time, 0),
	}, nil
}

type redlib struct {
	client      *http.Client
	pause       time.Duration // Before each listing.
	public, url string
}

func (r redlib) page(ctx context.Context, path string) (*html.Node, error) {
	content, err := request(ctx, r.client, http.MethodGet, r.url+path, nil, nil)
	if err != nil {
		return nil, err
	}
	return html.Parse(bytes.NewReader(content))
}

// longer are the periods kept beside each day's posts, with how often each is fetched.
var longer = []struct {
	name, label, title string
	every              time.Duration
}{
	{"week", "Week", "This Week", 6 * time.Hour},
	{"month", "Month", "This Month", 24 * time.Hour},
	{"year", "Year", "This Year", 24 * time.Hour},
	{"all", "All Time", "All Time", 24 * time.Hour},
}

// updateReddit saves the day's top posts from the subreddits Redlib follows by default, then
// updates at most one longer period, so they are never all fetched at once.
func (a *app) updateReddit(ctx context.Context) error {
	home, err := a.redlib.page(ctx, "/")
	if err != nil {
		return err
	}
	var subreddits []string
	if feeds := find(home, func(n *html.Node) bool { return attribute(n, "id") == "feed_list" }); feeds != nil {
		for link := range matches(feeds, func(n *html.Node) bool { return n.Data == "a" }) {
			// Redlib can list its own feeds of everything too.
			if name, ok := strings.CutPrefix(attribute(link, "href"), "/r/"); ok && name != "all" && name != "popular" {
				subreddits = append(subreddits, name)
			}
		}
	}
	if len(subreddits) == 0 {
		return fmt.Errorf("Redlib lists no subreddits")
	}
	if err := a.store.setSetting(ctx, "subreddits", strings.Join(subreddits, " ")); err != nil {
		return err
	}
	_, _, failed := a.fetchTop(ctx, subreddits, "day")
	for _, period := range longer {
		value, err := a.store.setting(ctx, "reddit-"+period.name)
		if err != nil {
			return err
		}
		fetched, _ := strconv.ParseInt(value, 10, 64)
		if time.Since(time.Unix(fetched, 0)) >= period.every {
			return errors.Join(failed, a.updatePeriod(ctx, subreddits, period.name))
		}
	}
	return failed
}

// updatePeriod replaces a longer period's posts, unless most subreddits didn't load.
func (a *app) updatePeriod(ctx context.Context, subreddits []string, period string) error {
	started := time.Now()
	posts, missed, failed := a.fetchTop(ctx, subreddits, period)
	if len(posts) == 0 || len(missed)*2 > len(subreddits) {
		return errors.Join(failed, fmt.Errorf("kept the old posts for %s: %d of %d subreddits didn't load", period, len(missed), len(subreddits)))
	}
	if err := a.store.list(ctx, period, posts, missed); err != nil {
		return err
	}
	return errors.Join(failed, a.store.setSetting(ctx, "reddit-"+period, strconv.FormatInt(started.Unix(), 10)))
}

// fetchTop saves a period's top posts and returns them with the subreddits that didn't load. A
// listing holds 25 posts, so small groups keep busy subreddits from crowding out quiet ones, and
// those left with none are fetched alone.
func (a *app) fetchTop(ctx context.Context, subreddits []string, period string) (posts []item, missed []string, failed error) {
	found := map[string]bool{}
	fetch := func(names ...string) error {
		if !wait(ctx, a.redlib.pause) {
			return ctx.Err()
		}
		page, err := a.redlib.page(ctx, "/r/"+strings.Join(names, "+")+"/top?t="+period)
		top := a.redlib.posts(page)
		if err == nil {
			err = a.store.save(ctx, top...)
		}
		if err != nil {
			missed = append(missed, names...)
			return err
		}
		for _, p := range top {
			found[strings.ToLower(p.Section)] = true
		}
		posts = append(posts, top...)
		return nil
	}
	for group := range slices.Chunk(subreddits, 6) {
		if err := fetch(group...); err != nil {
			failed = err
		}
	}
	for _, name := range subreddits {
		if ctx.Err() != nil {
			break
		}
		if found[strings.ToLower(name)] || slices.Contains(missed, name) {
			continue
		}
		// A private or banned subreddit always fails, so this doesn't count against the source.
		if err := fetch(name); err != nil {
			log.Printf("Reddit: %v", err)
		}
	}
	return posts, missed, cmp.Or(ctx.Err(), failed)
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
		i.Picture, i.Media = r.media(post)
		items = append(items, i)
	}
	return items
}

// media is a post's picture or video still, and what to show large. Posts marked NSFW or spoiler,
// and media Redlib doesn't serve itself, have none.
func (r redlib) media(post *html.Node) (picture string, large media) {
	if title := find(post, class("post_title")); find(title, class("nsfw")) != nil || find(title, class("spoiler")) != nil {
		return "", media{}
	}
	address := func(n *html.Node, name string) string {
		if path := attribute(n, name); strings.HasPrefix(path, "/") {
			return r.public + path
		}
		return ""
	}
	element := func(n *html.Node, name string) *html.Node {
		return find(n, func(n *html.Node) bool { return n.Data == name })
	}
	content := find(post, class("post_media_content"))
	if content == nil {
		return address(element(find(post, class("post_thumbnail")), "img"), "src"), media{}
	}
	if video := element(content, "video"); video != nil {
		large = media{Width: pixels(video, "width"), Height: pixels(video, "height"), MP4: address(video, "src")}
		for source := range matches(video, func(n *html.Node) bool { return n.Data == "source" }) {
			if attribute(source, "type") == "video/mp4" {
				large.MP4 = address(source, "src")
			} else {
				large.HLS = address(source, "src")
			}
		}
		if large.HLS != "" || large.MP4 != "" {
			large.Kind = "video"
		}
		return address(video, "poster"), large
	}
	picture = address(element(content, "img"), "src")
	if picture != "" {
		svg := element(content, "svg")
		large = media{Kind: "image", Width: pixels(svg, "width"), Height: pixels(svg, "height")}
	}
	return picture, large
}

// pixels reads a size such as 640 or 640px; others, such as 100%, are 0.
func pixels(n *html.Node, name string) int {
	size, _ := strconv.Atoi(strings.TrimSuffix(attribute(n, name), "px"))
	return size
}

const tallest = 512

// ShownWidth and ShownHeight keep the shape of media with a known size within the tallest shown.
func (m media) ShownWidth() int  { return m.Width * m.ShownHeight() / m.Height }
func (m media) ShownHeight() int { return min(m.Height, tallest) }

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

// feedEntry is a Miniflux entry.
type feedEntry struct {
	ID          int64
	ChangedAt   string    `json:"changed_at"`
	CommentsURL string    `json:"comments_url"`
	PublishedAt time.Time `json:"published_at"`
	Starred     bool
	Status      string
	Title, URL  string
	Feed        struct {
		FeedURL string `json:"feed_url"`
		Title   string
	}
}

func (m *miniflux) entries(ctx context.Context, query string) ([]feedEntry, error) {
	var page struct {
		Entries []feedEntry
		Total   int
	}
	err := m.call(ctx, http.MethodGet, "/entries?"+query, nil, &page)
	if err == nil && len(page.Entries) == 0 && page.Total > 0 {
		err = fmt.Errorf("Miniflux left out %d entries", page.Total)
	}
	return page.Entries, err
}

// updateFeeds sends Miniflux what it doesn't have yet, saves its new entries, and takes in what was
// read or starred there.
func (a *app) updateFeeds(ctx context.Context) error {
	failed := a.readChannels(ctx) // Before the lock, as presses wait for that.
	a.reading.Lock()
	defer a.reading.Unlock()
	failed = errors.Join(failed, a.tellMiniflux(ctx))
	err := a.readEntries(ctx)
	if err == nil {
		err = a.readChanges(ctx)
	}
	return errors.Join(failed, err)
}

// readEntries saves the entries added since the last one held.
func (a *app) readEntries(ctx context.Context) error {
	for {
		last, err := a.store.setting(ctx, "miniflux-entry")
		if err != nil {
			return err
		}
		if last == "" {
			last = "0"
		}
		entries, err := a.miniflux.entries(ctx, "order=id&direction=asc&limit=200&after_entry_id="+last)
		if err != nil || len(entries) == 0 {
			return err
		}
		var items []item
		channels := map[string]string{}
		for _, e := range entries {
			last = itoa(e.ID)
			if strings.Contains(e.URL, "youtube.com/shorts/") {
				continue
			}
			i := item{
				Source: "feed", ExternalID: last, Title: e.Title, URL: e.URL,
				DiscussionURL: e.CommentsURL, Section: e.Feed.Title, At: e.PublishedAt,
			}
			if video := i.Video(); video != "" {
				i.Source = "youtube"
				if channel := e.channel(); channel != "" {
					channels[i.URL] = channel
				}
				// One that the Today playlist held first becomes the entry.
				if err := a.store.exec(ctx, `UPDATE OR IGNORE items SET external_id = ? WHERE source = 'youtube' AND external_id = ?`, last, playlistVideo+video); err != nil {
					return err
				}
			}
			items = append(items, i)
		}
		if err := cmp.Or(a.store.save(ctx, items...), a.store.setChannels(ctx, channels)); err != nil {
			return err
		}
		if err := a.hearMiniflux(ctx, entries); err != nil {
			return err
		}
		if err := a.store.setSetting(ctx, "miniflux-entry", last); err != nil {
			return err
		}
	}
}

// readChanges takes in what was read or starred in Miniflux since the last change there, or
// everything that is the first time.
func (a *app) readChanges(ctx context.Context) error {
	seen, err := a.store.setting(ctx, "miniflux-changed")
	if err != nil {
		return err
	}
	newest, err := a.miniflux.entries(ctx, "order=changed_at&direction=desc&limit=1")
	if err != nil || len(newest) == 0 || newest[0].ChangedAt == seen {
		return err
	}
	queries := []string{"status=read", "starred=true"}
	if seen != "" {
		at, err := time.Parse(time.RFC3339, seen)
		if err != nil {
			return err
		}
		// A slow change can appear after one that started later.
		queries = []string{"changed_after=" + itoa(at.Add(-time.Minute).Unix())}
	}
	var changed []feedEntry
	for _, query := range queries {
		for last := int64(0); ; {
			entries, err := a.miniflux.entries(ctx, query+"&order=id&direction=asc&limit=200&after_entry_id="+itoa(last))
			if err != nil {
				return err
			}
			if len(entries) == 0 {
				break
			}
			for _, e := range entries {
				changed, last = append(changed, feedEntry{ID: e.ID, Starred: e.Starred, Status: e.Status}), e.ID
			}
		}
	}
	if err := a.hearMiniflux(ctx, changed); err != nil {
		return err
	}
	return a.store.setSetting(ctx, "miniflux-changed", newest[0].ChangedAt)
}

// hearMiniflux takes in whether entries held here are read and starred.
func (a *app) hearMiniflux(ctx context.Context, entries []feedEntry) error {
	byID := map[string]feedEntry{}
	var ids []string
	for _, e := range entries {
		byID[itoa(e.ID)] = e
		ids = append(ids, itoa(e.ID))
	}
	encoded, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	rows, err := a.store.db.QueryContext(ctx, `SELECT id, external_id FROM items WHERE `+isEntry+` AND external_id IN (SELECT value FROM json_each(?))`, string(encoded))
	if err != nil {
		return err
	}
	defer rows.Close()
	read, starred := map[int64]int{}, map[int64]int{}
	for rows.Next() {
		var id int64
		var external string
		if err := rows.Scan(&id, &external); err != nil {
			return err
		}
		starred[id] = 0
		if byID[external].Starred {
			starred[id] = 1
		}
		switch byID[external].Status {
		case "read":
			read[id] = 1
		case "unread":
			read[id] = 0
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if _, err := a.store.hear(ctx, "read", 0, read); err != nil {
		return err
	}
	changed, err := a.store.hear(ctx, "star", 0, starred)
	if changed && a.karakeep != nil {
		a.karakeep.sync()
	}
	if changed && a.youtube != nil {
		a.youtube.sync()
	}
	return err
}

// Queues is whether the item can go in Queue.
func (i item) Queues() bool { return i.Source == "podcast" || i.Video() != "" }

// Artwork is the address of an episode's show's square picture, or "".
func (i item) Artwork() string {
	if i.Show == "" {
		return ""
	}
	return "https://static.pocketcasts.com/discover/images/webp/480/" + i.Show + ".webp"
}

// Duration is an episode's length in hours and minutes, or "" when it isn't known.
func (i item) Duration() string {
	minutes := (i.Length + 30) / 60
	switch {
	case i.Length <= 0:
		return ""
	case minutes < 60:
		return strconv.Itoa(max(1, minutes)) + " Min"
	case minutes%60 == 0:
		return strconv.Itoa(minutes/60) + " Hr"
	}
	return fmt.Sprintf("%d Hr %d Min", minutes/60, minutes%60)
}

// Large is whether the item's picture or video is shown large.
func (i item) Large() bool { return i.Source == "youtube" || i.Media.Kind != "" }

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
