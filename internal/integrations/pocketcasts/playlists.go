package pocketcasts

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
)

type playlist struct {
	EpisodeOrder              []string
	Episodes                  []json.RawMessage
	IsDeleted, Manual         bool
	OriginalUUID, Title, UUID string
	SortType                  loose

	// The rules of a smart one. Its shows and two of the states have either name.
	AllPodcasts                 *bool
	Podcasts, PodcastUUIDs      uuids
	Unplayed                    bool
	InProgress, PartiallyPlayed bool
	Completed, Finished         bool
	Starred                     bool
	FilterHours                 loose
	FilterDuration              bool
	LongerThan, ShorterThan     loose // In minutes.
}

// uuids are IDs that come as a list, or as text with commas between them or a list in it.
type uuids struct {
	IDs   []string
	Said  bool // Whether there was anything but null.
	Wrong bool // Whether any couldn't be read.
}

func (u *uuids) UnmarshalJSON(content []byte) error {
	*u = uuids{Said: string(content) != "null"}
	var text string
	if json.Unmarshal(content, &text) == nil {
		if text = strings.TrimSpace(text); !strings.HasPrefix(text, "[") {
			u.add(strings.Split(text, ","))
			return nil
		}
		content = []byte(text)
	}
	var list []string
	u.Wrong = json.Unmarshal(content, &list) != nil
	u.add(list)
	return nil
}

func (u *uuids) add(ids []string) {
	for _, id := range ids {
		if id = strings.ToLower(strings.TrimSpace(id)); episodeUUID.MatchString(id) {
			u.IDs = append(u.IDs, id)
		} else if id != "" {
			u.Wrong = true
		}
	}
}

// shows are those that a smart playlist is of, unless it is of all.
func (l playlist) shows() uuids {
	if l.PodcastUUIDs.Said {
		return l.PodcastUUIDs
	}
	return l.Podcasts
}

func (l playlist) all() bool       { return l.AllPodcasts != nil && *l.AllPodcasts }
func (l playlist) completed() bool { return l.Completed || l.Finished }
func (l playlist) started() bool   { return l.InProgress || l.PartiallyPlayed }

// smart is whether it has any rules, rather than episodes the reader put in it.
func (l playlist) smart() bool {
	shows := l.shows()
	return !l.Manual && (l.all() || len(shows.IDs) > 0 || shows.Wrong || l.Unplayed || l.started() || l.completed() ||
		l.Starred || l.FilterHours.Value > 0 || l.FilterDuration)
}

// The orders a playlist can have. Another is the reader's own.
const (
	sortNewest = iota
	sortOldest
	sortShortest
	sortLongest
)

const longestAge = 100 * 366 * 24 // In hours, as more wouldn't fit in a duration.

// Lists are the reader's playlists, which are only read, as they are changed in Pocket Casts. One that is
// neither filled by hand nor has rules is left out.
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
		if !l.IsDeleted && (l.Manual || l.smart()) {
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
	if !l.Manual && len(l.Episodes) == 0 && len(l.EpisodeOrder) == 0 {
		return p.matching(ctx, remote, l)
	}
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
		if l.SortType.Known && l.SortType.Value <= sortLongest {
			return inOrder(l.SortType.Value, known[x.UUID], known[y.UUID])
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

// inOrder compares episodes by one of the orders a playlist can have.
func inOrder(order int64, one, other store.Item) int {
	switch order {
	case sortOldest:
		return one.At.Compare(other.At)
	case sortShortest: // One of unknown length goes last, as it does there.
		return cmp.Or(cmp.Compare(min(1, other.Length), min(1, one.Length)), cmp.Compare(one.Length, other.Length))
	case sortLongest:
		return cmp.Compare(other.Length, one.Length)
	}
	return other.At.Compare(one.At)
}

// matching are the episodes held here that fit a smart playlist's rules, for when Pocket Casts gives only the rules.
func (p *Service) matching(ctx context.Context, remote string, l playlist) ([]store.Entry, error) {
	shows := l.shows()
	if !l.all() && shows.Wrong {
		return nil, fmt.Errorf("/user/playlist/list: kept %q here, as its shows couldn't be read", l.Title)
	}
	if l.AllPodcasts == nil && !shows.Said {
		if held, err := p.store.HasEntries(ctx, integration.PocketCasts, remote); err != nil || held {
			return nil, cmp.Or(err, fmt.Errorf("/user/playlist/list: kept %q here, as nothing says which shows it is of", l.Title))
		}
	}
	items, err := p.store.Unarchived(ctx)
	if err != nil {
		return nil, err
	}
	inProgress, err := p.store.InProgress(ctx)
	if err != nil {
		return nil, err
	}
	started := map[int64]bool{}
	for _, i := range inProgress {
		started[i.ID] = true
	}
	since := time.Now().Add(-time.Duration(min(l.FilterHours.Value, longestAge)) * time.Hour)
	fits := func(i store.Item) bool {
		state := l.Unplayed
		if i.Watch == "watched" {
			state = l.completed()
		} else if started[i.ID] {
			state = l.started()
		}
		anyState := !l.Unplayed && !l.started() && !l.completed()
		length := int64(i.Length)
		return (l.all() || slices.Contains(shows.IDs, i.Show)) &&
			(anyState || state) &&
			(!l.Starred || i.Bookmarked > 0) &&
			(l.FilterHours.Value == 0 || i.At.After(since)) &&
			(!l.FilterDuration || length >= l.LongerThan.Value*60 && (l.ShorterThan.Value == 0 || length > 0 && length <= l.ShorterThan.Value*60))
	}
	items = slices.DeleteFunc(items, func(i store.Item) bool { return !fits(i) })
	slices.SortStableFunc(items, func(x, y store.Item) int { return inOrder(l.SortType.Value, x, y) })
	var entries []store.Entry
	for _, i := range items {
		entries = append(entries, store.Entry{Key: i.ExternalID, URL: i.URL, Title: i.Title, Section: i.Section, At: i.At})
	}
	return entries, nil
}
