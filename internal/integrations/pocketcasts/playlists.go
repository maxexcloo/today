package pocketcasts

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
)

type playlist struct {
	EpisodeOrder              []string
	Episodes                  []json.RawMessage
	IsDeleted, Manual         bool
	OriginalUUID, Title, UUID string
	SortType                  loose
}

// The orders a playlist can have. Another is the reader's own.
const (
	sortNewest = iota
	sortOldest
	sortShortest
	sortLongest
)

// Lists are the reader's playlists, which are only read, as they are changed in Pocket Casts. Smart ones are
// left out: they give rules over every episode of every show followed, archived or not, which aren't held here.
func (p *Service) Lists(ctx context.Context) ([]store.List, error) {
	var answer struct{ Playlists []playlist }
	if err := p.call(ctx, "/user/playlist/list", integration.Object{"m": "mobile", "v": 2}, &answer); err != nil {
		return nil, err
	}
	p.found = map[string]playlist{}
	var lists []store.List
	for _, l := range answer.Playlists {
		remote := strings.ToLower(cmp.Or(l.OriginalUUID, l.UUID))
		if remote == "" {
			return nil, errors.New("/user/playlist/list: a playlist without an ID in the answer")
		}
		if l.Manual && !l.IsDeleted {
			p.found[remote] = l
			lists = append(lists, store.List{Remote: remote, Title: cmp.Or(l.Title, "Untitled"), Size: -1})
		}
	}
	if len(answer.Playlists) > 0 && len(lists) == 0 {
		// The rest are there, so this isn't an empty answer: the last one was deleted.
		return nil, p.store.DropLists(ctx, integration.PocketCasts)
	}
	return lists, nil
}

// Entries are the episodes of a playlist that Lists just read.
func (p *Service) Entries(ctx context.Context, remote string) ([]store.Entry, error) {
	l := p.found[remote]
	episodes, whole := readEpisodes(l.Episodes)
	if !whole || l.Episodes == nil || len(l.EpisodeOrder) > len(l.Episodes) {
		return nil, fmt.Errorf("/user/playlist/list: kept %q here, as its episodes were missing or only partly there", l.Title)
	}
	if len(l.Episodes) == 0 && l.EpisodeOrder == nil {
		if held, err := p.store.HasEntries(ctx, integration.PocketCasts, remote); err != nil || held {
			return nil, cmp.Or(err, fmt.Errorf("/user/playlist/list: kept %q here, as nothing says that it is empty", l.Title))
		}
	}
	if _, err := p.take(ctx, episodes); err != nil {
		return nil, err
	}
	items, err := p.store.ByIDs(ctx, "podcast", uuidsOf(episodes))
	if err != nil {
		return nil, err
	}
	known := map[string]store.Item{}
	for _, i := range items {
		known[i.ExternalID] = i
	}
	place := map[string]int{}
	for n, uuid := range l.EpisodeOrder {
		place[strings.ToLower(uuid)] = n
	}
	slices.SortStableFunc(episodes, func(x, y episode) int {
		one, other := known[x.UUID], known[y.UUID]
		switch {
		case !l.SortType.Known:
		case l.SortType.Value == sortNewest:
			return other.At.Compare(one.At)
		case l.SortType.Value == sortOldest:
			return one.At.Compare(other.At)
		case l.SortType.Value == sortShortest: // One of unknown length goes last, as it does there.
			return cmp.Or(cmp.Compare(min(1, other.Length), min(1, one.Length)), cmp.Compare(one.Length, other.Length))
		case l.SortType.Value == sortLongest:
			return cmp.Compare(other.Length, one.Length)
		}
		return cmp.Compare(place[x.UUID], place[y.UUID])
	})
	var entries []store.Entry
	for _, e := range episodes {
		i, ok := known[e.UUID]
		if !ok {
			i = store.Item{At: e.at(), Title: cmp.Or(e.Title, "Untitled")}
		}
		entries = append(entries, store.Entry{Key: e.UUID, URL: store.EpisodeURL + e.UUID, Title: i.Title, Section: i.Section, At: i.At})
	}
	return entries, nil
}
