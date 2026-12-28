package main

import (
	"context"
	"html/template"
	"net/url"
	"strings"
	"time"

	"github.com/microcosm-cc/bluemonday"
	"golang.org/x/net/html"
)

const maxThreads = 60

var sanitiser = bluemonday.UGCPolicy().AddTargetBlankToFullyQualifiedLinks(true)

type thread struct {
	Body    template.HTML // The post's own text.
	Link    string        // What a saved Hacker News thread is about, if that is elsewhere.
	Replies []comment
}

type comment struct {
	Author  string
	Points  int
	At      time.Time
	Body    template.HTML
	Replies []comment
}

func (a *app) thread(ctx context.Context, i item) (thread, error) {
	if id := i.Thread(); id != "" {
		var story hnComment
		if err := getJSON(ctx, a.client, "https://hn.algolia.com/api/v1/items/"+id, &story); err != nil {
			return thread{}, err
		}
		return thread{Body: clean(story.Text), Link: story.URL, Replies: story.replies()}, nil
	}
	link, err := url.Parse(i.DiscussionURL)
	if err != nil {
		return thread{}, err
	}
	page, err := a.redlib.page(ctx, link.Path)
	if err != nil {
		return thread{}, err
	}
	return a.redlib.thread(page), nil
}

type hnComment struct {
	Author    string
	Children  []hnComment
	CreatedAt time.Time `json:"created_at"`
	Text      string
	URL       string // A story's.
}

func (c hnComment) replies() []comment {
	var replies []comment
	for _, child := range c.Children {
		if child.Text != "" {
			replies = append(replies, comment{Author: child.Author, At: child.CreatedAt, Body: clean(child.Text), Replies: child.replies()})
		}
	}
	return replies[:min(maxThreads, len(replies))]
}

func (r redlib) thread(page *html.Node) thread {
	return thread{Body: r.body(find(page, class("post_body"))), Replies: r.comments(find(page, func(n *html.Node) bool { return attribute(n, "id") == "comments" }))}
}

func (r redlib) comments(n *html.Node) []comment {
	var comments []comment
	for c := range matches(n, class("comment")) {
		body := find(c, class("comment_body"))
		if body == nil {
			continue
		}
		at, _ := time.Parse(redlibTime, attribute(find(c, class("created")), "title"))
		comments = append(comments, comment{
			Author:  strings.TrimPrefix(text(find(c, class("comment_author"))), "u/"),
			Points:  number(attribute(find(c, class("comment_score")), "title")),
			At:      at,
			Body:    r.body(body),
			Replies: r.comments(find(c, class("replies"))),
		})
	}
	return comments[:min(maxThreads, len(comments))]
}

// body points Redlib's own links back at it, and its images at this app.
func (r redlib) body(n *html.Node) template.HTML {
	if n == nil {
		return ""
	}
	var b strings.Builder
	for child := range n.Descendants() {
		for i, a := range child.Attr {
			if (a.Key == "href" || a.Key == "src") && strings.HasPrefix(a.Val, "/") && !strings.HasPrefix(a.Val, "//") {
				child.Attr[i].Val = r.public + a.Val
				if a.Key == "src" {
					child.Attr[i].Val = "/media" + a.Val
				}
			}
		}
	}
	for child := range n.ChildNodes() {
		html.Render(&b, child)
	}
	return clean(b.String())
}

func clean(s string) template.HTML { return template.HTML(strings.TrimSpace(sanitiser.Sanitize(s))) }
