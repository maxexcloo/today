// Package clean makes text from the internet safe to show. Every comment and post body goes through
// HTML before it reaches a page: it is the only way here to get a template.HTML from one.
package clean

import (
	"html/template"
	"strings"

	"github.com/microcosm-cc/bluemonday"
	"golang.org/x/net/html"
)

var (
	sanitiser = bluemonday.UGCPolicy().AddTargetBlankToFullyQualifiedLinks(true)
	plain     = bluemonday.StrictPolicy().AddSpaceWhenStrippingTag(true)
)

// HTML is a comment's or post's body with only harmless markup.
func HTML(s string) template.HTML { return template.HTML(strings.TrimSpace(sanitiser.Sanitize(s))) }

// Plain is a body's words alone, with a space between each.
func Plain(body template.HTML) string {
	return strings.Join(strings.Fields(html.UnescapeString(plain.Sanitize(string(body)))), " ")
}
