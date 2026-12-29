package stremio

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
)

const (
	atOnce     = 4 // Shows asked for together.
	maxShows   = 50
	showsEvery = 3 * time.Hour // Each show's episodes, as few have a new one each day.
	newFor     = 30 * 24 * time.Hour
	stremioWeb = "https://web.stremio.com/#/detail/"
)

var imdbID = regexp.MustCompile(`^tt[0-9]+$`)

// whole is a number that may be missing, text or a fraction, and is 0 when it isn't one.
type whole int64

func (n *whole) UnmarshalJSON(content []byte) error {
	*n = 0
	if f, err := strconv.ParseFloat(strings.Trim(string(content), `"`), 64); err == nil && f > 0 && f < 1<<53 {
		*n = whole(f)
	}
	return nil
}

// moment is a time that may be missing or empty, and is zero when it can't be read.
type moment struct{ time.Time }

func (m *moment) UnmarshalJSON(content []byte) error {
	var text string
	json.Unmarshal(content, &text)
	m.Time, _ = time.Parse(time.RFC3339, text)
	if m.Unix() <= 0 {
		m.Time = time.Time{}
	}
	return nil
}

// kept is a title in the library as Stremio gives it.
type kept struct {
	ID            string `json:"_id"`
	Name, Type    string
	Poster        string
	Removed, Temp bool
	Changed       moment `json:"_mtime"`
	ChangedToo    moment `json:"mtime"`
	State         struct {
		LastWatched                  moment
		TimeOffset, Duration         whole
		TimesWatched, FlaggedWatched whole
		VideoID                      string `json:"video_id"`
	}
}

// changed is when it last did there.
func (k kept) changed() time.Time {
	if k.Changed.IsZero() {
		return k.ChangedToo.Time
	}
	return k.Changed.Time
}

// recent is when it was last watched or changed.
func (k kept) recent() time.Time {
	if watched := k.State.LastWatched.Time; watched.After(k.changed()) {
		return watched
	}
	return k.changed()
}

// watching is whether it is in progress. A show's next episode has no length until it is played. One played without being added to the library is both removed and
// temporary, and is still among what Stremio itself offers to continue. Only removed is deleted.
func (k kept) watching() bool {
	return (!k.Removed || k.Temp) && k.State.TimeOffset > 0 && (k.State.Duration == 0 || k.State.TimeOffset < k.State.Duration)
}

// waiting is whether it was added to the library and not watched yet.
func (k kept) waiting() bool {
	return !k.Removed && !k.Temp && k.State.TimesWatched == 0 && k.State.FlaggedWatched == 0
}

// pictureHosts are Stremio's own and TMDB's, which some of its add-ons use. Pages may load pictures from these.
var pictureHosts = []string{"episodes.metahub.space", "image.tmdb.org", "images.metahub.space"}

// picture is an address if it is a picture on one of those hosts, or "".
func picture(address string) string {
	link, err := url.Parse(address)
	if err != nil || link.Scheme != "https" || link.User != nil || !slices.Contains(pictureHosts, link.Host) {
		return ""
	}
	return link.String()
}

// address is a title's page in Stremio, or an episode's.
func address(kind string, ids ...string) string {
	for n, id := range ids {
		ids[n] = url.PathEscape(id)
	}
	return stremioWeb + kind + "/" + strings.Join(ids, "/")
}

// title is what is stored of it.
func (k kept) title() store.Title {
	t := store.Title{ID: k.ID, Kind: store.StremioSeries, Name: strings.TrimSpace(k.Name), Section: "Show", Picture: picture(k.Poster), At: k.State.LastWatched.Time, Queued: k.watching() || k.waiting()}
	if k.Type == "movie" {
		t.Kind, t.Section = store.StremioMovie, "Film"
	}
	if t.At.IsZero() {
		t.At = k.changed()
	}
	// An add-on's poster can be on any host, but Stremio has one for every title on IMDb.
	if t.Picture == "" && imdbID.MatchString(k.ID) {
		t.Picture = "https://images.metahub.space/poster/small/" + k.ID + "/img"
	}
	t.URL = address(t.Kind, k.ID)
	if k.watching() {
		t.Section = "Watching"
		if next := k.State.VideoID; t.Kind == store.StremioSeries && next != "" && next != k.ID {
			t.Resume = address(t.Kind, k.ID, next)
		}
	}
	return t
}

// Sync reads the library, and then the new episodes of its shows. Only an answer with every title in it takes one
// that is missing out of Queue.
func (s *Service) Sync(ctx context.Context) error {
	rows, err := s.read(ctx)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		held, err := s.store.Since(ctx, "stremio", time.Time{})
		if err == nil && len(held) > 0 {
			err = errors.New("kept the shows and films here, as Stremio gave none")
		}
		return err
	}
	if s.episodesRead == nil || s.Everything() {
		s.episodesRead = map[string]time.Time{}
	}
	var titles []store.Title
	var shows []kept
	readable := 0
	for _, row := range rows {
		var k kept
		if json.Unmarshal(row, &k) != nil || k.ID == "" || k.Type == "" {
			continue
		}
		readable++
		if k.Type != "movie" && k.Type != "series" {
			continue
		}
		titles = append(titles, k.title())
		if k.Type == "series" && !k.Removed && imdbID.MatchString(k.ID) {
			shows = append(shows, k)
		}
	}
	if readable == 0 && len(rows) > 0 {
		return fmt.Errorf("datastoreGet: none of the %d titles could be read", len(rows))
	}
	if err := s.store.SaveLibrary(ctx, titles, readable == len(rows)); err != nil {
		return err
	}
	slices.SortStableFunc(shows, func(x, y kept) int { return y.recent().Compare(x.recent()) })
	return s.readEpisodes(ctx, shows[:min(len(shows), maxShows)])
}

// readEpisodes stores the new episodes of the shows that are due. One that Cinemeta can't give is left for next time, and the reader
// is told. It not having a show is no failure, unless it has none of several.
func (s *Service) readEpisodes(ctx context.Context, shows []kept) error {
	all := len(shows)
	shows = slices.DeleteFunc(shows, func(k kept) bool { return time.Since(s.episodesRead[k.ID]) < showsEvery })
	found, failures := make([][]store.Title, len(shows)), make([]error, len(shows))
	var group errgroup.Group
	group.SetLimit(atOnce)
	for n, show := range shows {
		group.Go(func() error {
			found[n], failures[n] = s.episodes(ctx, show)
			return nil
		})
	}
	group.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err := s.store.SaveEpisodes(ctx, slices.Concat(found...)); err != nil {
		return err
	}
	unknown := func(err error) bool { return integration.IsStatus(err, http.StatusNotFound) }
	none := all > 1 && len(shows) == all && !slices.ContainsFunc(failures, func(err error) bool { return !unknown(err) })
	failed := 0
	for n, err := range failures {
		if err != nil {
			log.Printf("Stremio: %s: %v", shows[n].ID, err)
		}
		if err == nil || unknown(err) && !none {
			s.episodesRead[shows[n].ID] = time.Now()
		} else {
			failed++
		}
	}
	if failed > 0 {
		return fmt.Errorf("Cinemeta didn't give the episodes of %d of %d shows", failed, len(shows))
	}
	return nil
}

// episodes are a show's that came out lately. Specials are left out.
func (s *Service) episodes(ctx context.Context, show kept) ([]store.Title, error) {
	content, err := integration.Request(ctx, s.open, http.MethodGet, s.Cinemeta+"/meta/series/"+show.ID+".json", http.Header{"Accept": {"application/json"}, "User-Agent": {"today"}}, nil)
	if err != nil {
		return nil, err
	}
	var answer struct {
		Meta struct {
			Name   string
			Videos []json.RawMessage
		}
	}
	if json.Unmarshal(content, &answer) != nil || answer.Meta.Videos == nil {
		return nil, errors.New("no episodes in the answer")
	}
	now := time.Now()
	var episodes []store.Title
	for _, row := range answer.Meta.Videos {
		var v struct {
			ID                      string
			Season, Episode, Number whole
			Name, Title, Thumbnail  string
			Released                moment
		}
		if json.Unmarshal(row, &v) != nil || v.ID == "" || v.Season == 0 || v.Released.After(now) || v.Released.Before(now.Add(-newFor)) {
			continue
		}
		name := fmt.Sprintf("S%02dE%02d", v.Season, cmp.Or(v.Episode, v.Number))
		if title := strings.TrimSpace(cmp.Or(v.Title, v.Name)); title != "" {
			name += " · " + title
		}
		episodes = append(episodes, store.Title{
			ID: v.ID, Kind: store.StremioEpisode, Name: name, URL: address(store.StremioSeries, show.ID, v.ID),
			Section: strings.TrimSpace(cmp.Or(show.Name, answer.Meta.Name)), Picture: picture(v.Thumbnail), At: v.Released.Time,
		})
	}
	return episodes, nil
}
