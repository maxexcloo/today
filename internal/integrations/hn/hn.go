// Package hn brings Hacker News: its front page, comments and search.
package hn

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/maxexcloo/today/internal/clean"
	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
	"golang.org/x/sync/errgroup"
)

const (
	api    = "https://hacker-news.firebaseio.com/v0"
	search = "https://hn.algolia.com/api/v1"

	threadsAsked = 5                   // At once, of the saved threads that aren't stories here.
	threadsEvery = 30 * 24 * time.Hour // How long until one is asked for again, even if it is gone.
	threadsRetry = 24 * time.Hour      // The same for one that failed.
)

// Service is Hacker News. It needs no setting up.
type Service struct {
	*integration.Job
	client    *http.Client
	refreshed time.Time // When the last two days' stories last were.
	store     *store.Store
}

// New is one that isn't started yet.
func New(client *http.Client, st *store.Store) *Service {
	s := &Service{client: client, store: st}
	s.Job = integration.NewJob(integration.HackerNews, "Hacker News", 5*time.Minute, s.update)
	return s
}

// Meta describes it.
func (s *Service) Meta() integration.Meta {
	return integration.Meta{ID: integration.HackerNews, Name: "Hacker News", Section: "News", Source: "hn", Label: "Hacker News", Configured: true}
}

// Connected is always true, as it has no sign-in.
func (s *Service) Connected(context.Context) bool { return true }

// update saves the front page, with which stories are on it, and refreshes the last two days' stories hourly. An error or
// an empty front page leaves the ones last on it, and a story that fails doesn't hold up the rest. Then it reads the
// numbers of a few saved threads.
func (s *Service) update(ctx context.Context) error {
	var front []int64
	if err := integration.GetJSON(ctx, s.client, api+"/topstories.json", &front); err != nil {
		return err
	}
	var homepage []string
	ids := map[string]bool{}
	for _, id := range front[:min(30, len(front))] {
		homepage = append(homepage, strconv.FormatInt(id, 10))
		ids[homepage[len(homepage)-1]] = true
	}
	if time.Since(s.refreshed) >= time.Hour {
		recent, err := s.store.Since(ctx, "hn", time.Now().Add(-48*time.Hour))
		if err != nil {
			return err
		}
		for _, i := range recent {
			ids[i.ExternalID] = true
		}
		s.refreshed = time.Now()
	}
	var group errgroup.Group
	group.SetLimit(6)
	for id := range ids {
		group.Go(func() error {
			story, err := s.Story(ctx, id)
			if err != nil || story.Title == "" {
				return err
			}
			story.At = time.Now()
			return s.store.Save(ctx, story)
		})
	}
	failed := group.Wait()
	if len(homepage) == 0 {
		return failed
	}
	return errors.Join(failed, s.store.SetHomepage(ctx, homepage), s.readThreads(ctx))
}

// readThreads asks for the numbers of the last saved threads that are due. One that is gone or fails keeps those it had.
func (s *Service) readThreads(ctx context.Context) error {
	ids, err := s.store.ThreadsDue(ctx, threadsAsked)
	if err != nil {
		return err
	}
	var failed error
	for _, id := range ids {
		story, err := s.Story(ctx, id)
		wait := threadsEvery
		if err != nil {
			failed, wait = errors.Join(failed, err), threadsRetry
		}
		if err := s.store.ThreadAsked(ctx, id, story, time.Now().Add(wait)); err != nil {
			return errors.Join(failed, err)
		}
	}
	return failed
}

// Story is a story dated when it was posted, or an empty item if the ID isn't one's.
func (s *Service) Story(ctx context.Context, id string) (store.Item, error) {
	var story struct {
		Deleted, Dead bool
		Descendants   int
		Score         int
		Time          int64
		Title, URL    string
	}
	if err := integration.GetJSON(ctx, s.client, api+"/item/"+id+".json", &story); err != nil {
		return store.Item{}, err
	}
	if story.Deleted || story.Dead || story.Title == "" {
		return store.Item{}, nil
	}
	return store.Item{
		Source: "hn", ExternalID: id, Title: story.Title, URL: cmp.Or(story.URL, store.HackerNewsThread+id), DiscussionURL: store.HackerNewsThread + id,
		Points: story.Score, Comments: story.Descendants, At: time.Unix(story.Time, 0),
	}, nil
}

// Thread is a story's comments.
func (s *Service) Thread(ctx context.Context, i store.Item) (integration.Thread, error) {
	var story comment
	if err := integration.GetJSON(ctx, s.client, search+"/items/"+i.Thread(), &story); err != nil {
		return integration.Thread{}, err
	}
	return integration.Thread{Body: clean.HTML(quoted(story.Text)), Link: story.URL, Replies: story.replies(story.Author)}, nil
}

type comment struct {
	Author    string
	Children  []comment
	CreatedAt time.Time `json:"created_at"`
	Text      string
	URL       string // A story's.
}

// quoted marks up the paragraphs that quote someone, which Hacker News only starts with a >, and the first, which
// it leaves bare.
func quoted(text string) string {
	parts := strings.Split(text, "<p>")
	for n, part := range parts {
		quote, ok := strings.CutPrefix(strings.TrimSpace(part), "&gt;")
		if ok {
			parts[n] = "<blockquote>" + strings.TrimSpace(strings.TrimSuffix(quote, "</p>")) + "</blockquote>"
		} else if part != "" {
			parts[n] = "<p>" + part
		}
	}
	return strings.Join(parts, "")
}

func (c comment) replies(poster string) []integration.Comment {
	var replies []integration.Comment
	for _, child := range c.Children {
		if child.Text != "" {
			replies = append(replies, integration.Comment{
				Author: child.Author, Poster: poster != "" && child.Author == poster, At: child.CreatedAt, Body: clean.HTML(quoted(child.Text)), Replies: child.replies(poster),
			})
		}
	}
	return replies[:min(integration.MaxThreads, len(replies))]
}

// Search finds a page of stories on all of Hacker News, and whether more follow. They
// aren't stored, so ones that aren't items here have no ID.
func (s *Service) Search(ctx context.Context, q string, page, size int) ([]store.Item, bool, error) {
	var found struct {
		Hits []struct {
			CreatedAt   time.Time `json:"created_at"`
			NumComments int       `json:"num_comments"`
			ObjectID    string
			Points      int
			Title, URL  string
		}
		NbPages int
	}
	query := url.Values{"hitsPerPage": {strconv.Itoa(size)}, "page": {strconv.Itoa(page)}, "query": {q}, "tags": {"story"}}
	if err := integration.GetJSON(ctx, s.client, search+"/search?"+query.Encode(), &found); err != nil {
		return nil, false, err
	}
	var ids []string
	for _, hit := range found.Hits {
		ids = append(ids, hit.ObjectID)
	}
	stored, err := s.store.ByIDs(ctx, "hn", ids)
	if err != nil {
		return nil, false, err
	}
	var items []store.Item
	for _, hit := range found.Hits {
		if n := slices.IndexFunc(stored, func(i store.Item) bool { return i.ExternalID == hit.ObjectID }); n >= 0 {
			items = append(items, stored[n])
			continue
		}
		thread := store.HackerNewsThread + hit.ObjectID
		items = append(items, store.Item{
			Source: "hn", ExternalID: hit.ObjectID, Title: hit.Title, URL: cmp.Or(hit.URL, thread), DiscussionURL: thread,
			Points: hit.Points, Comments: hit.NumComments, At: hit.CreatedAt,
		})
	}
	return items, page+1 < found.NbPages, nil
}
