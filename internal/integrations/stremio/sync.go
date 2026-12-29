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
	atOnce     = 4              // Shows and films asked for together.
	most       = 50             // Of each.
	filmsEvery = 24 * time.Hour // Each film's date, until it is out.
	showsEvery = 3 * time.Hour  // Each show's episodes, as few have a new one each day.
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
	State         *state // Missing only from a record that isn't whole.
}

type state struct {
	LastWatched                  moment
	TimeOffset, Duration         whole
	TimesWatched, FlaggedWatched whole
	VideoID                      string `json:"video_id"`
	Watched                      string // Which of a show's episodes were, for watchedAmong.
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

// inLibrary is whether the reader added it there.
func (k kept) inLibrary() bool { return !k.Removed && !k.Temp }

// watched is whether it was, and isn't in progress again. Stremio marks a show once any episode was, and has one with
// another to go on to in progress.
func (k kept) watched() bool {
	return !k.watching() && (k.State.TimesWatched > 0 || k.State.FlaggedWatched > 0)
}

// waiting is whether it was added to the library and not watched yet.
func (k kept) waiting() bool {
	return k.inLibrary() && k.State.TimesWatched == 0 && k.State.FlaggedWatched == 0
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
	t := store.Title{ID: k.ID, Kind: store.StremioSeries, Name: strings.TrimSpace(k.Name), Section: "Show", Picture: picture(k.Poster), At: k.State.LastWatched.Time,
		Queued: k.watching() || k.waiting(), Kept: k.inLibrary(), Watched: k.watched()}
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
	if t.Watched {
		t.Section = "Watched"
	}
	if k.watching() {
		t.Section = store.StremioWatching
		if k.State.Duration > 0 { // A show's next episode has none until it is played. Both are in milliseconds.
			t.Position, t.Length = int(k.State.TimeOffset/1000), int(k.State.Duration/1000)
		}
		if next := k.State.VideoID; t.Kind == store.StremioSeries && next != "" && next != k.ID {
			t.Resume = address(t.Kind, k.ID, next)
		}
	}
	return t
}

// answer is what Cinemeta said of a show or film.
type answer struct {
	at       time.Time
	out      bool     // Whether it is a film that came out, which needn't be asked for again.
	videos   []string // The IDs of all of a show's, in Stremio's order, or none when some couldn't be read.
	episodes []store.Title
	ahead    store.Upcoming
}

// due is whether to ask again.
func (a answer) due(k kept) bool {
	if k.Type == "movie" {
		return !a.out && time.Since(a.at) >= filmsEvery
	}
	return time.Since(a.at) >= showsEvery
}

// Sync reads the library, and then the new and upcoming episodes of its shows and the dates of its films. Only an
// answer with every title in it takes one that is missing out of the library and Queue.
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
	if s.answers == nil || s.Everything() {
		s.answers = map[string]answer{}
	}
	var titles []store.Title
	var films, shows []kept
	readable := 0
	for _, row := range rows {
		var k kept
		if json.Unmarshal(row, &k) != nil || k.ID == "" || k.Type == "" || k.State == nil {
			continue
		}
		readable++
		if k.Type != "movie" && k.Type != "series" {
			continue
		}
		titles = append(titles, k.title())
		if !imdbID.MatchString(k.ID) {
			continue
		}
		if k.Type == "movie" && k.waiting() && !k.watching() {
			films = append(films, k)
		} else if k.Type == "series" && !k.Removed {
			shows = append(shows, k)
		}
	}
	if readable == 0 {
		return fmt.Errorf("datastoreGet: none of the %d titles could be read", len(rows))
	}
	if err := s.store.SaveLibrary(ctx, titles, readable == len(rows)); err != nil {
		return err
	}
	if err := s.store.ReleaseEpisodes(ctx); err != nil {
		return err
	}
	failed := s.ask(ctx, slices.Concat(lately(shows), lately(films)))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return cmp.Or(s.markWatched(ctx, shows), failed)
}

// lately are the last watched or changed, as many as are asked for.
func lately(titles []kept) []kept {
	slices.SortStableFunc(titles, func(x, y kept) int { return y.recent().Compare(x.recent()) })
	return titles[:min(len(titles), most)]
}

// markWatched keeps which episodes were watched, for the shows whose own order is known. It can change each time
// the library is read, without asking for the show again.
func (s *Service) markWatched(ctx context.Context, shows []kept) error {
	var known, watched []string
	for _, k := range shows {
		videos := s.answers[k.ID].videos
		if among, ok := watchedAmong(k.State.Watched, videos); ok {
			known, watched = append(known, videos...), append(watched, among...)
		}
	}
	return s.store.SetWatched(ctx, known, watched)
}

// ask stores what Cinemeta says of the shows and films that are due. One that it can't give is left for next time, and
// the reader is told. It not having one is no failure, unless it has none of several.
func (s *Service) ask(ctx context.Context, titles []kept) error {
	all := len(titles)
	titles = slices.DeleteFunc(titles, func(k kept) bool { return !s.answers[k.ID].due(k) })
	found, failures := make([]answer, len(titles)), make([]error, len(titles))
	var group errgroup.Group
	group.SetLimit(atOnce)
	for n, title := range titles {
		group.Go(func() error {
			if title.Type == "movie" {
				found[n], failures[n] = s.film(ctx, title)
			} else {
				found[n], failures[n] = s.episodes(ctx, title)
			}
			return nil
		})
	}
	group.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var ahead []store.Upcoming
	var episodes []store.Title
	for n, a := range found {
		if failures[n] == nil {
			ahead, episodes = append(ahead, a.ahead), append(episodes, a.episodes...)
		}
	}
	if err := cmp.Or(s.store.SaveUpcoming(ctx, ahead), s.store.SaveEpisodes(ctx, episodes)); err != nil {
		return err
	}
	unknown := func(err error) bool { return integration.IsStatus(err, http.StatusNotFound) }
	none := all > 1 && len(titles) == all && !slices.ContainsFunc(failures, func(err error) bool { return !unknown(err) })
	failed := 0
	for n, err := range failures {
		id := titles[n].ID
		if err != nil {
			log.Printf("Stremio: %s: %v", id, err)
		}
		if err != nil && (!unknown(err) || none) {
			failed++
			continue
		}
		if err != nil {
			found[n].videos = s.answers[id].videos
		}
		s.answers[id] = answer{at: time.Now(), out: found[n].out, videos: found[n].videos}
	}
	if failed > 0 {
		return fmt.Errorf("Cinemeta didn't give %d of %d shows and films", failed, len(titles))
	}
	return nil
}

// meta reads a show or film in Cinemeta.
func (s *Service) meta(ctx context.Context, k kept, into any) error {
	content, err := integration.Request(ctx, s.open, http.MethodGet, s.Cinemeta+"/meta/"+k.Type+"/"+k.ID+".json", http.Header{"Accept": {"application/json"}, "User-Agent": {"today"}}, nil)
	if err != nil {
		return err
	}
	var answer struct{ Meta json.RawMessage }
	if json.Unmarshal(content, &answer) != nil || len(answer.Meta) == 0 || json.Unmarshal(answer.Meta, into) != nil {
		return errors.New("nothing about it in the answer")
	}
	return nil
}

// film is when a film comes out, which can be missing. Cinemeta gives the day it does in cinemas, as midnight in UTC.
func (s *Service) film(ctx context.Context, k kept) (answer, error) {
	var found struct {
		ID       string
		Released moment
	}
	if err := s.meta(ctx, k, &found); err != nil {
		return answer{}, err
	}
	if found.ID == "" {
		return answer{}, errors.New("no film in the answer")
	}
	t := k.title()
	a := answer{ahead: store.Upcoming{Of: t}}
	if found.Released.IsZero() {
		return a, nil
	}
	year, month, day := found.Released.UTC().Date()
	t.At = time.Date(year, month, day, 0, 0, 0, 0, time.Local)
	a.out, a.ahead.Whole = !t.At.After(time.Now()), true
	if !a.out {
		a.ahead.Titles = []store.Title{t}
	}
	return a, nil
}

// video is an episode as Cinemeta gives it.
type video struct {
	ID                      string
	Season, Episode, Number whole
	Name, Title, Thumbnail  string
	Released                moment
}

// episodes are a show's that came out lately, and those with a date ahead. Specials are left out.
func (s *Service) episodes(ctx context.Context, show kept) (answer, error) {
	var found struct {
		Name   string
		Videos []json.RawMessage
	}
	if err := s.meta(ctx, show, &found); err != nil {
		return answer{}, err
	}
	if found.Videos == nil {
		return answer{}, errors.New("no episodes in the answer")
	}
	var videos []video
	for _, row := range found.Videos {
		var v video
		if json.Unmarshal(row, &v) == nil && v.ID != "" {
			videos = append(videos, v)
		}
	}
	// Stremio numbers what was watched in this order.
	slices.SortStableFunc(videos, func(x, y video) int {
		return cmp.Or(cmp.Compare(x.Season, y.Season), cmp.Compare(x.Episode, y.Episode), x.Released.Compare(y.Released.Time))
	})
	of := show.title()
	a := answer{ahead: store.Upcoming{Of: of, Whole: len(videos) > 0 && len(videos) == len(found.Videos)}}
	now := time.Now()
	for _, v := range videos {
		if a.ahead.Whole {
			a.videos = append(a.videos, v.ID)
		}
		if v.Season == 0 || v.Released.Before(now.Add(-store.EpisodesNewFor)) {
			continue
		}
		name := fmt.Sprintf("S%02dE%02d", v.Season, cmp.Or(v.Episode, v.Number))
		if title := strings.TrimSpace(cmp.Or(v.Title, v.Name)); title != "" {
			name += " · " + title
		}
		t := store.Title{
			ID: v.ID, Kind: store.StremioEpisode, Name: name, URL: address(store.StremioSeries, show.ID, v.ID),
			Section: strings.TrimSpace(cmp.Or(show.Name, found.Name)), Picture: picture(v.Thumbnail), At: v.Released.Time,
		}
		if v.Released.After(now) {
			t.Picture = of.Picture // Few have a still of their own yet.
			a.ahead.Titles = append(a.ahead.Titles, t)
		} else {
			a.episodes = append(a.episodes, t)
		}
	}
	return a, nil
}
