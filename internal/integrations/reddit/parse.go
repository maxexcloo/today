package reddit

import (
	"html/template"
	"strconv"
	"strings"
	"time"

	"github.com/maxexcloo/today/internal/clean"
	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
	"golang.org/x/net/html"
)

const redlibTime = "Jan 02 2006, 15:04:05 MST"

func (s *Service) posts(page *html.Node) []store.Item {
	var items []store.Item
	for post := range clean.Matches(page, clean.Class("post")) {
		comments := clean.Find(post, clean.Class("post_comments"))
		title := clean.Find(post, clean.Class("post_title"))
		if comments == nil || title == nil {
			continue
		}
		discussion := clean.Attribute(comments, "href")
		i := store.Item{
			Source: "reddit", ExternalID: clean.Attribute(post, "id"), DiscussionURL: s.redlib.PublicURL + discussion, URL: s.redlib.PublicURL + discussion,
			Section:  strings.TrimPrefix(clean.Text(clean.Find(post, clean.Class("post_subreddit"))), "r/"),
			Points:   number(clean.Attribute(clean.Find(post, clean.Class("post_score")), "title")),
			Comments: number(clean.Attribute(comments, "title")),
		}
		var flair []string
		for _, class := range []string{"post_flair", "nsfw", "spoiler"} {
			if text := clean.Text(clean.Find(title, clean.Class(class))); text != "" {
				flair = append(flair, text)
			}
		}
		i.Flair = strings.Join(flair, " · ")
		for link := range clean.Matches(title, func(n *html.Node) bool { return n.Data == "a" }) {
			i.Title = clean.Text(link) // The last link; flair comes first.
		}
		if link := clean.Attribute(clean.Find(post, clean.Class("post_thumbnail")), "href"); strings.HasPrefix(link, "http") {
			i.URL = link
		}
		at, err := time.Parse(redlibTime, clean.Attribute(clean.Find(post, clean.Class("created")), "title"))
		if err != nil || i.Title == "" {
			continue
		}
		i.At = at
		i.Picture, i.Media = s.media(post)
		items = append(items, i)
	}
	return items
}

// media is a post's picture or video still, and what to show large. Posts marked NSFW or spoiler,
// and media Redlib doesn't serve itself, have none.
func (s *Service) media(post *html.Node) (picture string, large store.Media) {
	if title := clean.Find(post, clean.Class("post_title")); clean.Find(title, clean.Class("nsfw")) != nil || clean.Find(title, clean.Class("spoiler")) != nil {
		return "", store.Media{}
	}
	address := func(n *html.Node, name string) string {
		if path := clean.Attribute(n, name); strings.HasPrefix(path, "/") {
			return s.redlib.PublicURL + path
		}
		return ""
	}
	element := func(n *html.Node, name string) *html.Node {
		return clean.Find(n, func(n *html.Node) bool { return n.Data == name })
	}
	content := clean.Find(post, clean.Class("post_media_content"))
	if content == nil {
		return address(element(clean.Find(post, clean.Class("post_thumbnail")), "img"), "src"), store.Media{}
	}
	if video := element(content, "video"); video != nil {
		large = store.Media{Width: pixels(video, "width"), Height: pixels(video, "height"), MP4: address(video, "src")}
		for source := range clean.Matches(video, func(n *html.Node) bool { return n.Data == "source" }) {
			if clean.Attribute(source, "type") == "video/mp4" {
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
		large = store.Media{Kind: "image", Width: pixels(svg, "width"), Height: pixels(svg, "height")}
	}
	return picture, large
}

// pixels reads a size such as 640 or 640px; others, such as 100%, are 0.
func pixels(n *html.Node, name string) int {
	size, _ := strconv.Atoi(strings.TrimSuffix(clean.Attribute(n, name), "px"))
	return size
}

// number reads the leading digits of a count such as "418 comments"; hidden scores are 0.
func number(count string) int {
	first, _, _ := strings.Cut(strings.TrimSpace(count), " ")
	n, _ := strconv.Atoi(first)
	return n
}

func (s *Service) thread(page *html.Node) integration.Thread {
	return integration.Thread{Body: s.body(clean.Find(page, clean.Class("post_body"))), Replies: s.comments(clean.Find(page, func(n *html.Node) bool { return clean.Attribute(n, "id") == "comments" }))}
}

func (s *Service) comments(n *html.Node) []integration.Comment {
	var comments []integration.Comment
	for c := range clean.Matches(n, clean.Class("comment")) {
		body := clean.Find(c, clean.Class("comment_body"))
		if body == nil {
			continue
		}
		at, _ := time.Parse(redlibTime, clean.Attribute(clean.Find(c, clean.Class("created")), "title"))
		by := clean.Find(c, clean.Class("comment_author"))
		author := strings.TrimPrefix(clean.Text(by), "u/")
		comments = append(comments, integration.Comment{
			Author:  author,
			Poster:  clean.Class("op")(by) && author != "[deleted]", // Those are all the same to Redlib.
			Points:  number(clean.Attribute(clean.Find(c, clean.Class("comment_score")), "title")),
			At:      at,
			Body:    s.body(body),
			Replies: s.comments(clean.Find(c, clean.Class("replies"))),
		})
	}
	return comments[:min(integration.MaxThreads, len(comments))]
}

// body points Redlib's own links back at it, and its images at this app.
func (s *Service) body(n *html.Node) template.HTML {
	if n == nil {
		return ""
	}
	var b strings.Builder
	for child := range n.Descendants() {
		for i, a := range child.Attr {
			if (a.Key == "href" || a.Key == "src") && strings.HasPrefix(a.Val, "/") && !strings.HasPrefix(a.Val, "//") {
				child.Attr[i].Val = s.redlib.PublicURL + a.Val
				if a.Key == "src" {
					child.Attr[i].Val = "/media" + a.Val
				}
			}
		}
	}
	for child := range n.ChildNodes() {
		html.Render(&b, child)
	}
	return clean.HTML(b.String())
}
