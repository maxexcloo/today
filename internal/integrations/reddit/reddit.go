// Package reddit brings the top posts of the subreddits Redlib follows by default, with their comments and
// media, all through Redlib.
package reddit

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/maxexcloo/today/internal/clean"
	"github.com/maxexcloo/today/internal/config"
	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
	"golang.org/x/net/html"
)

// Service is Reddit as Redlib shows it.
type Service struct {
	*integration.Job
	client *http.Client
	redlib config.Redlib
	store  *store.Store
	tried  map[string]time.Time // When each longer period last was, whether or not it worked.

	Pause time.Duration // Before each listing.
}

// New is one that isn't started yet.
func New(conf config.Redlib, client *http.Client, st *store.Store) *Service {
	s := &Service{client: client, redlib: conf, store: st, tried: map[string]time.Time{}, Pause: 3 * time.Second}
	s.Job = integration.NewJob(integration.Reddit, "Reddit", time.Hour, s.update)
	return s
}

// Meta describes it.
func (s *Service) Meta() integration.Meta {
	return integration.Meta{ID: integration.Reddit, Name: "Reddit", Section: "News", Source: "reddit", Label: "Reddit", Follows: "Subreddits", Configured: true}
}

// Connected is always true, as Redlib has no sign-in.
func (s *Service) Connected(context.Context) bool { return true }

// Routes serve Reddit's media.
func (s *Service) Routes() map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{"GET /media/": s.serveMedia}
}

// Original is a page's address on Redlib, for the reader's browser.
func (s *Service) Original(path string) string { return s.redlib.PublicURL + path }

// Thread is a post's own text and comments.
func (s *Service) Thread(ctx context.Context, i store.Item) (integration.Thread, error) {
	link, err := url.Parse(i.DiscussionURL)
	if err != nil {
		return integration.Thread{}, err
	}
	page, err := s.page(ctx, link.Path)
	if err != nil {
		return integration.Thread{}, err
	}
	return s.thread(page), nil
}

func (s *Service) page(ctx context.Context, path string) (*html.Node, error) {
	content, err := integration.Request(ctx, s.client, http.MethodGet, s.redlib.URL+path, nil, nil)
	if err != nil {
		return nil, err
	}
	return html.Parse(bytes.NewReader(content))
}

// longer are the periods kept beside each day's posts, with how often each is fetched.
var longer = []struct {
	name  string
	every time.Duration
}{{"week", 6 * time.Hour}, {"month", 24 * time.Hour}, {"year", 24 * time.Hour}, {"all", 24 * time.Hour}}

// update saves the day's top posts from the subreddits Redlib follows by default, then
// updates at most one longer period, so they are never all fetched at once.
func (s *Service) update(ctx context.Context) error {
	home, err := s.page(ctx, "/")
	if err != nil {
		return err
	}
	var subreddits []string
	if feeds := clean.Find(home, func(n *html.Node) bool { return clean.Attribute(n, "id") == "feed_list" }); feeds != nil {
		for link := range clean.Matches(feeds, func(n *html.Node) bool { return n.Data == "a" }) {
			// Redlib can list its own feeds of everything too.
			if name, ok := strings.CutPrefix(clean.Attribute(link, "href"), "/r/"); ok && name != "all" && name != "popular" {
				subreddits = append(subreddits, name)
			}
		}
	}
	if len(subreddits) == 0 {
		return fmt.Errorf("Redlib lists no subreddits")
	}
	if err := s.store.SetSetting(ctx, "subreddits", strings.Join(subreddits, " ")); err != nil {
		return err
	}
	_, _, failed := s.fetchTop(ctx, subreddits, "day")
	var due []string
	for _, period := range longer {
		value, err := s.store.Setting(ctx, "reddit-"+period.name)
		if err != nil {
			return err
		}
		fetched, _ := strconv.ParseInt(value, 10, 64)
		if time.Since(time.Unix(fetched, 0)) >= period.every {
			due = append(due, period.name)
		}
	}
	if len(due) == 0 {
		return failed
	}
	// One that fails stays due, so the one tried longest ago goes first and it can't hold up the rest.
	period := slices.MinFunc(due, func(x, y string) int { return s.tried[x].Compare(s.tried[y]) })
	s.tried[period] = time.Now()
	return errors.Join(failed, s.updatePeriod(ctx, subreddits, period))
}

// updatePeriod replaces a longer period's posts, unless most subreddits didn't load.
func (s *Service) updatePeriod(ctx context.Context, subreddits []string, period string) error {
	started := time.Now()
	posts, missed, failed := s.fetchTop(ctx, subreddits, period)
	if len(posts) == 0 || len(missed)*2 > len(subreddits) {
		return errors.Join(failed, fmt.Errorf("kept the old posts for %s: %d of %d subreddits didn't load", period, len(missed), len(subreddits)))
	}
	if err := s.store.SetPeriod(ctx, period, posts, missed); err != nil {
		return err
	}
	return errors.Join(failed, s.store.SetSetting(ctx, "reddit-"+period, strconv.FormatInt(started.Unix(), 10)))
}

// fetchTop saves a period's top posts and returns them with the subreddits that didn't load. A
// listing holds 25 posts, so small groups keep busy subreddits from crowding out quiet ones, and
// those left with none are fetched alone.
func (s *Service) fetchTop(ctx context.Context, subreddits []string, period string) (posts []store.Item, missed []string, failed error) {
	found := map[string]bool{}
	fetch := func(names ...string) error {
		if !integration.Pause(ctx, s.Pause) {
			return ctx.Err()
		}
		page, err := s.page(ctx, "/r/"+strings.Join(names, "+")+"/top?t="+period)
		top := s.posts(page)
		if err == nil {
			err = s.store.Save(ctx, top...)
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
