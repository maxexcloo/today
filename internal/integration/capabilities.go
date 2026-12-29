package integration

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"time"

	"github.com/maxexcloo/today/internal/store"
)

// Router is an integration with routes of its own, by their patterns.
type Router interface {
	Routes() map[string]http.HandlerFunc
}

// Connector is an integration the reader signs in to from its pages.
type Connector interface{ Prompt() Prompt }

// Disconnector is an integration the reader can sign out of again. Only the sign-in is forgotten: everything
// stored from the service stays.
type Disconnector interface {
	Disconnect(ctx context.Context) error
}

// Prompt offers to connect a service.
type Prompt struct {
	Address string // Where the button posts to.
	Use     string // What connecting it adds.
	Soon    string // What its page says once it is connected.

	Password bool // Whether its page asks for an email and password or a key, instead of giving a code.
}

// Pairer is an integration signed in to with a code or password, on a page at its prompt's address that shows how
// that goes.
type Pairer interface {
	Connector
	Pairing() Pairing
}

// Pairing is a sign-in, from asking for a code until it is approved or ends. One with a password never waits.
type Pairing struct {
	State      string // waiting, connected, expired, refused or failed, or "" without one
	Code, Link string
	Until      time.Time
}

// Shelf is an integration whose lists are read.
type Shelf interface {
	Lists(ctx context.Context) ([]store.List, error)
	Entries(ctx context.Context, remote string) ([]store.Entry, error)
}

// Editor is an integration whose lists the reader can also change from here.
type Editor interface {
	Shelf
	Create(ctx context.Context, title string) (remote string, err error)
	Rename(ctx context.Context, remote, title string) error
	// Delete succeeds if the list has already gone there.
	Delete(ctx context.Context, remote string) error
	// Find gives the item's key in a list, or "" when it isn't there.
	Find(ctx context.Context, remote string, i store.Item) (key string, err error)
	Add(ctx context.Context, remote string, i store.Item) (key string, err error)
	// Remove takes an address out of a list. The keys known for it may be out of date or missing.
	Remove(ctx context.Context, remote, url string, keys []string) error
}

// ErrRefused is a service never accepting an entry, such as a deleted video.
var ErrRefused = errors.New("refused")

// ErrFull is a refusal because the list holds all it can.
var ErrFull = fmt.Errorf("%w as it is full", ErrRefused)

// Extra is an integration that also syncs something apart, whose statuses Settings shows under its own.
type Extra interface{ Extras() []Status }

// Discusser is an integration with comments on its items.
type Discusser interface {
	Thread(ctx context.Context, i store.Item) (Thread, error)
}

// MaxThreads is how many replies are shown to a post or comment.
const MaxThreads = 60

// Thread is a post's own text and its comments.
type Thread struct {
	Body    template.HTML // Only ever from clean.HTML.
	Link    string        // What a saved Hacker News thread is about, if that is elsewhere.
	Replies []Comment
}

// Comment is a comment with those under it.
type Comment struct {
	Author  string
	Poster  bool // Whether they posted what is discussed.
	Points  int
	At      time.Time
	Body    template.HTML // Only ever from clean.HTML.
	Replies []Comment
}

// Count is how many comments the thread has at any depth.
func (t Thread) Count() int { return count(t.Replies) }

func count(comments []Comment) int {
	n := len(comments)
	for _, c := range comments {
		n += count(c.Replies)
	}
	return n
}

// Mirror is an integration that shows another site's pages, and knows their addresses there.
type Mirror interface {
	Original(path string) string
}

// Library is an integration that finds stories on its whole site, beyond those stored here.
type Library interface {
	// Story is one by its ID there, or an empty item if the ID isn't one's.
	Story(ctx context.Context, id string) (store.Item, error)
	// Search is a page of what matches, counting from 0, and whether more follow.
	Search(ctx context.Context, query string, page, size int) ([]store.Item, bool, error)
}

// Assistant is an integration that writes about stories.
type Assistant interface {
	// Briefing is the last one made, or an empty one.
	Briefing(ctx context.Context) (Briefing, error)
	// Summary is the one held for an item's comments, or "" when there is none or it is out of date.
	Summary(ctx context.Context, i store.Item, t Thread) (string, error)
	Summarise(ctx context.Context, i store.Item, t Thread) (string, error)
}

// Briefing is a few of the day's stories in a sentence each.
type Briefing struct {
	At     time.Time
	Points []Point
	Told   []int64 // The items of this and earlier ones, the newest first, which the next leaves out.
}

// Point is a sentence about an item.
type Point struct {
	ID   int64
	Text string
}

// DayContext is an integration that knows what the reader's day holds.
type DayContext interface {
	// Day is today's last summary, or an empty one when there is none from today.
	Day(ctx context.Context) (DaySummary, error)
}

// DaySummary is the reader's day in a line or two. A last event or reminder such as "+2 more" counts those left out.
type DaySummary struct {
	At        time.Time `json:"at"`
	Weather   string    `json:"weather,omitempty"`
	Events    []string  `json:"events,omitempty"`
	Reminders []string  `json:"reminders,omitempty"`
}

// Empty is whether there is nothing to show.
func (d DaySummary) Empty() bool {
	return d.Weather == "" && len(d.Events) == 0 && len(d.Reminders) == 0
}
