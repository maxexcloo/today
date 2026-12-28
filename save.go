package main

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html"
)

// save bookmarks and likes any link, and adds it to a list if one is given.
func (a *app) save(w http.ResponseWriter, r *http.Request) {
	address := strings.TrimSpace(r.FormValue("url"))
	link, err := url.Parse(address)
	if err != nil || link.Scheme != "http" && link.Scheme != "https" || link.Hostname() == "" {
		http.Error(w, "Enter a link starting with http:// or https://.", http.StatusBadRequest)
		return
	}
	var l list
	chosen := r.FormValue("list")
	if chosen != "" {
		if l, err = a.list(r.Context(), chosen); err == nil && (l.Service != "karakeep" || !l.Editable) {
			err = sql.ErrNoRows
		}
		if err != nil {
			fail(w, err)
			return
		}
	}
	i, err := a.linked(r.Context(), address)
	if err == nil {
		err = a.store.together(r.Context(), func(exec execute) error {
			err := bookmark(exec, i.ID)
			if err == nil && chosen != "" {
				err = want(exec, l, i.URL, i.ID, true)
			}
			if err != nil {
				return err
			}
			return a.like(exec, i.ID)
		})
	}
	if err != nil {
		fail(w, err)
		return
	}
	a.karakeep.sync()
	changed(w, r, i.ID)
}

// linked is the item for an address, stored first if there is none. A Hacker News thread is its
// story, so that its comments open here.
func (a *app) linked(ctx context.Context, address string) (item, error) {
	if id := threadID(address); id != "" {
		address = hackerNewsThread + id
		if items, err := a.store.items(ctx, "source = 'hn' AND external_id = ?", id); err != nil || len(items) > 0 {
			return append(items, item{})[0], err
		}
		story, err := a.hackerNewsStory(ctx, id)
		if err != nil {
			return item{}, err
		}
		if story.Title != "" {
			return a.keep(ctx, story)
		}
	}
	items, err := a.store.items(ctx, "source != 'youtube' AND ? IN (url, discussion_url)", address)
	if err != nil {
		return item{}, err
	}
	if len(items) > 0 {
		return slices.MaxFunc(items, func(x, y item) int { return cmp.Compare(x.Bookmarked, y.Bookmarked) }), nil
	}
	return a.keep(ctx, item{
		Source: "link", ExternalID: address, Title: cmp.Or(a.pageTitle(ctx, address), address), URL: address, Section: domain(address), At: time.Now(),
	})
}

// keep saves an item and gives it as stored.
func (a *app) keep(ctx context.Context, i item) (item, error) {
	if err := a.store.save(ctx, i); err != nil {
		return item{}, err
	}
	items, err := a.store.items(ctx, "source = ? AND external_id = ?", i.Source, i.ExternalID)
	return append(items, item{})[0], err
}

// threadID is the ID in a Hacker News thread's address, or "".
func threadID(address string) string {
	link, err := url.Parse(address)
	if err != nil || domain(address) != "news.ycombinator.com" || link.Path != "/item" {
		return ""
	}
	id, err := strconv.ParseUint(link.Query().Get("id"), 10, 63)
	if err != nil {
		return ""
	}
	return strconv.FormatUint(id, 10)
}

// pageTitle is a page's title, or "" if it can't be read soon.
func (a *app) pageTitle(ctx context.Context, address string) string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	content, err := request(ctx, a.client, http.MethodGet, address, nil, nil)
	if err != nil {
		log.Printf("Page title: %v", err)
		return ""
	}
	page, err := html.Parse(bytes.NewReader(content[:min(len(content), 1<<20)]))
	if err != nil {
		return ""
	}
	// Pictures in a page can have titles too.
	title := text(find(page, func(n *html.Node) bool { return n.Data == "title" && n.Namespace == "" }))
	if !utf8.ValidString(title) {
		return ""
	}
	return strings.Join(strings.Fields(title), " ")
}
