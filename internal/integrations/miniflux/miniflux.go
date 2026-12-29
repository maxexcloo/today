// Package miniflux brings the reader's feeds, and keeps what they read and star the same there and here.
package miniflux

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/maxexcloo/today/internal/config"
	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
)

// Service is the reader's Miniflux.
type Service struct {
	*integration.Job
	client  *http.Client
	conf    config.Service
	starred func() // Runs when something was starred there, or no longer is.
	store   *store.Store

	sending atomic.Bool // Whether a send is waiting to start.
	reading sync.Mutex  // Held while Miniflux is told or read, so an answer can't undo what it is being sent.
}

// New is one that isn't started yet.
func New(conf config.Service, client *http.Client, st *store.Store, starred func()) *Service {
	m := &Service{client: integration.KeyClient(client), conf: conf, starred: starred, store: st}
	m.Job = integration.NewJob(integration.Miniflux, "Feeds", 5*time.Minute, m.Update)
	return m
}

// Meta describes it.
func (m *Service) Meta() integration.Meta {
	return integration.Meta{ID: integration.Miniflux, Name: "Miniflux", Section: "News", Source: "feed", Label: "Feeds", Configured: m.conf.URL != "", Env: []string{"MINIFLUX_URL", "MINIFLUX_API_KEY"}}
}

// Connected is whether it is set up, as its key is its sign-in.
func (m *Service) Connected(context.Context) bool { return m.conf.URL != "" }

// SendNow sends what the reader pressed in the background, without waiting for an update. One still to start covers it.
func (m *Service) SendNow() {
	if m.sending.CompareAndSwap(false, true) {
		go m.Send()
	}
}

func (m *Service) call(ctx context.Context, method, path string, body, into any) error {
	content, err := integration.Request(ctx, m.client, method, m.conf.URL+"/v1"+path, http.Header{"X-Auth-Token": {m.conf.Key}}, body)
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

func (m *Service) entries(ctx context.Context, query string) ([]feedEntry, error) {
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

// Update sends Miniflux what it doesn't have yet, saves its new entries, and takes in what was
// read or starred there.
func (m *Service) Update(ctx context.Context) error {
	failed := m.readChannels(ctx) // Before the lock, as presses wait for that.
	m.reading.Lock()
	defer m.reading.Unlock()
	failed = errors.Join(failed, m.tell(ctx))
	err := m.readEntries(ctx)
	if err == nil {
		err = m.readChanges(ctx)
	}
	return errors.Join(failed, err)
}

// readEntries saves the entries added since the last one held.
func (m *Service) readEntries(ctx context.Context) error {
	for {
		last, err := m.store.Setting(ctx, "miniflux-entry")
		if err != nil {
			return err
		}
		if last == "" {
			last = "0"
		}
		entries, err := m.entries(ctx, "order=id&direction=asc&limit=200&after_entry_id="+last)
		if err != nil || len(entries) == 0 {
			return err
		}
		var items []store.Item
		channels := map[string]string{}
		for _, e := range entries {
			last = itoa(e.ID)
			if strings.Contains(e.URL, "youtube.com/shorts/") {
				continue
			}
			i := store.Item{
				Source: "feed", ExternalID: last, Title: e.Title, URL: e.URL,
				DiscussionURL: e.CommentsURL, Section: e.Feed.Title, At: e.PublishedAt,
			}
			if video := i.Video(); video != "" {
				i.Source = "youtube"
				if channel := e.channel(); channel != "" {
					channels[i.URL] = channel
				}
				// One that the Today playlist held first becomes the entry.
				if err := m.store.Adopt(ctx, video, last); err != nil {
					return err
				}
			}
			items = append(items, i)
		}
		if err := cmp.Or(m.store.Save(ctx, items...), m.store.SetChannels(ctx, channels)); err != nil {
			return err
		}
		if err := m.hear(ctx, entries); err != nil {
			return err
		}
		if err := m.store.SetSetting(ctx, "miniflux-entry", last); err != nil {
			return err
		}
	}
}

// readChanges takes in what was read or starred in Miniflux since the last change there, or
// everything that is the first time.
func (m *Service) readChanges(ctx context.Context) error {
	seen, err := m.store.Setting(ctx, "miniflux-changed")
	if err != nil {
		return err
	}
	newest, err := m.entries(ctx, "order=changed_at&direction=desc&limit=1")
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
			entries, err := m.entries(ctx, query+"&order=id&direction=asc&limit=200&after_entry_id="+itoa(last))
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
	if err := m.hear(ctx, changed); err != nil {
		return err
	}
	return m.store.SetSetting(ctx, "miniflux-changed", newest[0].ChangedAt)
}

// hear takes in whether entries held here are read and starred.
func (m *Service) hear(ctx context.Context, entries []feedEntry) error {
	byID := map[string]feedEntry{}
	var ids []string
	for _, e := range entries {
		byID[itoa(e.ID)] = e
		ids = append(ids, itoa(e.ID))
	}
	items, err := m.store.FeedItems(ctx, ids)
	if err != nil {
		return err
	}
	read, starred := map[int64]int{}, map[int64]int{}
	for external, id := range items {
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
	if _, err := m.store.Hear(ctx, "read", 0, read); err != nil {
		return err
	}
	changed, err := m.store.Hear(ctx, "star", 0, starred)
	if changed {
		m.starred()
	}
	return err
}

// tell sends the presses it doesn't have yet. The caller holds m.reading.
func (m *Service) tell(ctx context.Context) error {
	presses, err := m.store.Presses(ctx, "read", "star")
	if err != nil {
		return err
	}
	type choice struct {
		kind  string
		value int
	}
	batches := map[choice][]store.Press{}
	for _, p := range presses {
		if p.Entry != 0 {
			batches[choice{p.Kind, p.Value}] = append(batches[choice{p.Kind, p.Value}], p)
		}
	}
	var failed error
	for chosen, batch := range batches {
		var entries []int64
		for _, p := range batch {
			entries = append(entries, p.Entry)
		}
		update := integration.Object{"entry_ids": entries}
		if chosen.kind == "star" {
			update["starred"] = chosen.value == 1
		} else {
			update["status"] = map[int]string{0: "unread", 1: "read"}[chosen.value]
		}
		err := m.call(ctx, http.MethodPut, "/entries", update, nil)
		if err == nil {
			err = m.store.Told(ctx, batch...)
		}
		failed = errors.Join(failed, err)
	}
	return failed
}

// Send tells Miniflux what was pressed, one call at a time, so an undo can't be overtaken by
// the change it undoes. What fails is sent again with the next update.
func (m *Service) Send() {
	m.reading.Lock()
	defer m.reading.Unlock()
	m.sending.Store(false) // Before the presses are read, so that a later one is sent too.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := m.tell(ctx); err != nil {
		log.Printf("Miniflux: %v", err)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
