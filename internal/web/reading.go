package web

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
)

// What a reader such as the KOReader plugin needs besides the rest of the JSON API: the stories of a page, in its order
// and with its filters, and the thread of one.

// errComments is for a thread that Hacker News or Redlib didn't give.
var errComments = errors.New("comments")

// listed is a story in a list or at the top of its thread.
type listed struct {
	entry
	Place    string `json:"place"`    // Its subreddit as r/name, or its site, feed, channel or show.
	Flair    string `json:"flair"`    // A Reddit post's, with whether it is marked NSFW or a spoiler.
	Heading  string `json:"heading"`  // The day or period it is under.
	Unlikely bool   `json:"unlikely"` // Whether the reader probably won't like it, which has those last in each day.
	Read     bool   `json:"read"`
	Saved    bool   `json:"saved"`
	Thread   string `json:"thread"` // The address here of its thread, or "" when it has none.
}

func listing(c card, g group) listed {
	thread := story{c.Item}.Page()
	if thread != "" {
		thread = "/api" + thread
	}
	return listed{entries([]store.Item{c.Item}, 1)[0], story{c.Item}.Place(), c.Flair, g.day, g.Unlikely, c.Seen(), c.Kept, thread}
}

// choiceAnswer is a way to narrow or sort a list, by the name its address takes.
type choiceAnswer struct {
	Name    string         `json:"name"`
	Label   string         `json:"label"`
	Options []optionAnswer `json:"options"`
}

type optionAnswer struct {
	Label   string `json:"label"`
	Value   string `json:"value"`
	Current bool   `json:"current"`
}

// offered are the choices the view's page has.
func (v view) offered() []choiceAnswer {
	offered := []choiceAnswer{}
	add := func(name, label, current string, choices []string) {
		c := choiceAnswer{Name: name, Label: label}
		for n := 0; n < len(choices); n += 2 {
			c.Options = append(c.Options, optionAnswer{choices[n], choices[n+1], choices[n+1] == current})
		}
		if len(c.Options) > 0 {
			offered = append(offered, c)
		}
	}
	add("t", "Period", v.Period, v.periods())
	add("sort", "Sort", v.Sort, v.sorts())
	add("top", "Filter", v.Top, v.tops())
	return offered
}

// storiesJSON is a page of Hacker News's, Reddit's or Saved's stories as their own pages have them, or of top, which is
// the best unread of today and yesterday. Choices a page doesn't have are left out, as it does.
func (s *server) storiesJSON(r *http.Request) (any, error) {
	ctx, query := r.Context(), r.URL.Query()
	preferences, err := s.store.Preferences(ctx)
	if err != nil {
		return nil, err
	}
	v := view{
		Day: query.Get("day"), Period: query.Get("t"), Ranked: preferences.Ranking && s.registry.Has(integration.AI),
		Sort: query.Get("sort"), Source: query.Get("source"), Sub: query.Get("sub"), Top: query.Get("top"), Unread: query.Get("unread") == "1",
	}
	if v.Source != "reddit" {
		v.Period, v.Sub = "", ""
	}
	if v.periodTitle() == "" {
		v.Period = ""
	}
	v = v.known()
	from := 0
	if query.Has("from") {
		if from, err = strconv.Atoi(query.Get("from")); err != nil || from < 0 {
			return nil, badRequest("from must be a whole number from 0")
		}
	}

	now := time.Now()
	all := v
	all.Unread = false // What was read still counts for from, so that reading a page never makes the next one skip any.
	var groups []group
	next := ""
	switch v.Source {
	case "hn", "reddit":
		last := store.Midnight(now)
		if v.Period == "" && v.Day != "" {
			if last, err = parseDay(v.Day); err != nil {
				return nil, err
			}
		}
		shown, err := s.dated(ctx, all, last, time.Time{})
		if err != nil {
			return nil, err
		}
		groups, next = shown.groups, shown.next
		if v.Unread && next != "" {
			if next, err = s.earlier(ctx, v, last.AddDate(0, 0, -1)); err != nil {
				return nil, err
			}
		}
	case "saved":
		if !s.registry.Has(integration.Karakeep) {
			return nil, sql.ErrNoRows
		}
		items, err := s.store.Saved(ctx)
		if err != nil {
			return nil, err
		}
		if err := s.number(ctx, items); err != nil {
			return nil, err
		}
		groups = []group{{Cards: cards(all.order(items), 1)}}
	case "top":
		items, _, err := s.best(ctx, now)
		if err != nil {
			return nil, err
		}
		groups = []group{{Cards: cards(items[:min(pageSize, len(items))], 1)}} // Each one read leaves it, so it has one page.
	default:
		return nil, badRequest("source must be hn, reddit, saved or top")
	}
	if _, err := s.markKept(ctx, groups); err != nil {
		return nil, err
	}
	answer := struct {
		Items   []listed       `json:"items"`
		Choices []choiceAnswer `json:"choices"`
		More    string         `json:"more"` // The address of the next page, or "" after the last.
	}{Items: []listed{}, Choices: v.offered()}
	continued := func(day string, from int) string {
		query.Del("day")
		query.Del("from")
		if day != "" {
			query.Set("day", day)
		}
		if from > 0 {
			query.Set("from", strconv.Itoa(from))
		}
		return (&url.URL{Path: r.URL.Path, RawQuery: query.Encode()}).String()
	}
	if next != "" {
		answer.More = continued(next, 0)
	}
	at := 0
	for _, g := range groups {
		for _, c := range g.Cards {
			if at++; at <= from || v.Unread && c.Seen() {
				continue
			}
			if len(answer.Items) == pageSize {
				answer.More = continued(v.Day, at-1)
				return answer, nil
			}
			answer.Items = append(answer.Items, listing(c, g))
		}
	}
	return answer, nil
}

type subredditAnswer struct {
	Name   string `json:"name"`
	Unread int    `json:"unread"` // Of today and yesterday.
}

// subredditsJSON are those in the sidebar, in its order.
func (s *server) subredditsJSON(r *http.Request) (any, error) {
	today := store.Midnight(time.Now())
	tallies, err := s.store.Tallies(r.Context(), today.AddDate(0, 0, -1), today.AddDate(0, 0, 1), "")
	if err != nil {
		return nil, err
	}
	affinity, err := s.affinity(r)
	if err != nil {
		return nil, err
	}
	places, err := s.followed(r.Context(), view{}, "reddit", tallies, affinity)
	if err != nil {
		return nil, err
	}
	found := []subredditAnswer{}
	for _, p := range places {
		found = append(found, subredditAnswer{strings.TrimPrefix(p.Label, "r/"), p.Count})
	}
	return struct {
		Subreddits []subredditAnswer `json:"subreddits"`
	}{found}, nil
}

type commentAnswer struct {
	Author  string          `json:"author"`
	Poster  bool            `json:"poster"`
	Points  int             `json:"points"` // 0 on Hacker News, which doesn't say.
	At      *time.Time      `json:"at"`
	Body    string          `json:"body"` // Sanitised HTML.
	Replies []commentAnswer `json:"replies"`
}

func commentAnswers(comments []integration.Comment) []commentAnswer {
	answers := []commentAnswer{}
	for _, c := range comments {
		answers = append(answers, commentAnswer{c.Author, c.Poster, c.Points, stamp(c.At), string(c.Body), commentAnswers(c.Replies)})
	}
	return answers
}

// threadJSON is a story with its comments, asked for live at the addresses their pages have here with /api before them.
// It only gives a summary that is already held, and leaves the story unread.
func (s *server) threadJSON(r *http.Request) (any, error) {
	ctx := r.Context()
	i, _, err := s.discussed(r)
	if err != nil {
		return nil, err
	}
	discussion, err := s.thread(ctx, i)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errComments, err)
	}
	i.Comments = max(i.Comments, discussion.Count())
	summary := ""
	if assistant, ok := s.summariser(discussion); ok {
		if summary, err = assistant.Summary(ctx, i, discussion); err != nil {
			return nil, err
		}
	}
	shown := []group{{Cards: cards([]store.Item{i}, 1)}}
	if _, err := s.markKept(ctx, shown); err != nil {
		return nil, err
	}
	return struct {
		Item    listed          `json:"item"`
		Link    string          `json:"link"` // What a saved thread is about, when that is elsewhere.
		Body    string          `json:"body"` // Sanitised HTML.
		Summary string          `json:"summary"`
		Replies []commentAnswer `json:"replies"`
	}{listing(shown[0].Cards[0], shown[0]), discussion.Link, string(discussion.Body), summary, commentAnswers(discussion.Replies)}, nil
}
