package clean

import (
	"iter"
	"slices"
	"strings"

	"golang.org/x/net/html"
)

func Attribute(n *html.Node, name string) string {
	if n != nil {
		for _, a := range n.Attr {
			if a.Key == name {
				return a.Val
			}
		}
	}
	return ""
}

func Class(name string) func(*html.Node) bool {
	return func(n *html.Node) bool { return slices.Contains(strings.Fields(Attribute(n, "class")), name) }
}

// Matches are the outermost elements under n that match, so a comment's replies stay with it.
func Matches(n *html.Node, match func(*html.Node) bool) iter.Seq[*html.Node] {
	return func(yield func(*html.Node) bool) { walk(n, match, yield) }
}

func walk(n *html.Node, match, yield func(*html.Node) bool) bool {
	if n == nil {
		return true
	}
	for child := range n.ChildNodes() {
		if child.Type == html.ElementNode && match(child) {
			if !yield(child) {
				return false
			}
		} else if !walk(child, match, yield) {
			return false
		}
	}
	return true
}

func Find(n *html.Node, match func(*html.Node) bool) *html.Node {
	for found := range Matches(n, match) {
		return found
	}
	return nil
}

func Text(n *html.Node) string {
	if n == nil {
		return ""
	}
	var b strings.Builder
	for child := range n.Descendants() {
		if child.Type == html.TextNode {
			b.WriteString(child.Data)
		}
	}
	return strings.TrimSpace(b.String())
}
