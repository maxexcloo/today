package trakt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/maxexcloo/today/internal/store"
)

const (
	calendarDays = 14 // Before today.
	maxPages     = 20 // Of each half of the watchlist.
	pageSize     = 100
	stremio      = "https://web.stremio.com/#/detail/"
)

var imdbID = regexp.MustCompile(`^tt[0-9]+$`)

// named is an episode, show or film as Trakt gives it. Anything but its ID can be missing or null.
type named struct {
	Title          string
	Season, Number int
	Year           int
	IDs            struct {
		Trakt      int64
		IMDb, Slug string
	}
}

// page is its name in an address at Trakt.
func (n named) page() string {
	if n.IDs.Slug != "" {
		return url.PathEscape(n.IDs.Slug)
	}
	return strconv.FormatInt(n.IDs.Trakt, 10)
}

// address is where a show or film opens: in Stremio, or at Trakt when its ID at IMDb isn't known.
func address(kind string, n named) string {
	series, pages := "series", "shows/"
	if kind == store.TraktMovie {
		series, pages = "movie", "movies/"
	}
	if imdbID.MatchString(n.IDs.IMDb) {
		return stremio + series + "/" + n.IDs.IMDb
	}
	return store.TraktSite + pages + n.page()
}

// episodeAddress is the same for an episode, which Stremio names by its show.
func episodeAddress(show, e named) string {
	if id := show.IDs.IMDb; imdbID.MatchString(id) {
		return fmt.Sprintf("%s/%s:%d:%d", address(store.TraktShow, show), id, e.Season, e.Number)
	}
	return fmt.Sprintf("%s/seasons/%d/episodes/%d", address(store.TraktShow, show), e.Season, e.Number)
}

// Sync reads the new episodes and the watchlist. One part failing doesn't stop the rest, unless the sign-in
// has gone.
func (s *Service) Sync(ctx context.Context) error {
	var failed error
	for _, step := range []func() error{
		func() error { return s.readEpisodes(ctx) },
		func() error { return s.readWatchlist(ctx, store.TraktShow) },
		func() error { return s.readWatchlist(ctx, store.TraktMovie) },
	} {
		err := step()
		failed = errors.Join(failed, err)
		if errors.Is(err, errConnect) || errors.Is(err, errDisconnected) || ctx.Err() != nil {
			break
		}
	}
	return failed
}

// readEpisodes stores those of the reader's shows that aired in the last two weeks. Trakt's days are in UTC, and
// those still to air today are left for later.
func (s *Service) readEpisodes(ctx context.Context) error {
	now := time.Now()
	path := fmt.Sprintf("/calendars/my/shows/%s/%d", now.UTC().AddDate(0, 0, -calendarDays).Format(time.DateOnly), calendarDays+1)
	var rows []json.RawMessage
	if err := s.read(ctx, path, &rows); err != nil {
		return err
	}
	if rows == nil {
		return errors.New(path + ": no episodes in the answer")
	}
	var episodes []store.Title
	readable := 0
	for _, row := range rows {
		var each struct {
			FirstAired    time.Time `json:"first_aired"`
			Episode, Show named
		}
		if json.Unmarshal(row, &each) != nil || each.Episode.IDs.Trakt <= 0 || each.FirstAired.IsZero() || each.Show.page() == "0" {
			continue
		}
		readable++
		if each.FirstAired.After(now) {
			continue
		}
		name := fmt.Sprintf("S%02dE%02d", each.Episode.Season, each.Episode.Number)
		if title := strings.TrimSpace(each.Episode.Title); title != "" {
			name += " · " + title
		}
		episodes = append(episodes, store.Title{
			ID: each.Episode.IDs.Trakt, Name: name, URL: episodeAddress(each.Show, each.Episode), Section: strings.TrimSpace(each.Show.Title), At: each.FirstAired,
		})
	}
	if readable == 0 && len(rows) > 0 {
		return fmt.Errorf("%s: none of the %d episodes could be read", path, len(rows))
	}
	return s.store.SaveEpisodes(ctx, episodes)
}

// readWatchlist stores the shows or films on the watchlist. Trakt can give any number of them at once, so pages
// are read until one has nothing new. Only then is a title that is missing taken as having left.
func (s *Service) readWatchlist(ctx context.Context, kind string) error {
	section := map[string]string{store.TraktMovie: "Film", store.TraktShow: "Show"}[kind]
	path := "/sync/watchlist/" + kind + "s"
	var titles []store.Title
	var failed error
	seen, given, whole, ended := map[int64]bool{}, 0, true, false
	for page := 1; page <= maxPages && !ended; page++ {
		var rows []json.RawMessage
		failed = s.read(ctx, fmt.Sprintf("%s?limit=%d&page=%d", path, pageSize, page), &rows)
		if failed == nil && rows == nil {
			failed = errors.New(path + ": no titles in the answer")
		}
		if failed != nil {
			break
		}
		given += len(rows)
		ended = true
		for _, row := range rows {
			var each struct {
				ListedAt    time.Time `json:"listed_at"`
				Movie, Show named
			}
			err := json.Unmarshal(row, &each)
			found := each.Show
			if kind == store.TraktMovie {
				found = each.Movie
			}
			id := found.IDs.Trakt
			if err != nil || id <= 0 {
				whole = false
				continue
			}
			if seen[id] {
				continue
			}
			seen[id], ended = true, false
			name := strings.TrimSpace(found.Title)
			if name != "" && found.Year > 0 {
				name = fmt.Sprintf("%s (%d)", name, found.Year)
			}
			titles = append(titles, store.Title{ID: id, Name: name, URL: address(kind, found), Section: section, At: each.ListedAt})
		}
	}
	if failed == nil && len(titles) == 0 && given > 0 {
		failed = fmt.Errorf("%s: none of the %d titles could be read", path, given)
	}
	return errors.Join(failed, s.store.SaveWatchlist(ctx, kind, titles, whole && ended && failed == nil))
}
