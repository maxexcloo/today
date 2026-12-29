package pocketcasts

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
)

// episode is what Pocket Casts says of one. Its show's ID has either name, and a playlist has names of
// its own for both.
type episode struct {
	UUID, Episode                       string
	Podcast, PodcastUUID, PodcastTitle  string
	Published, Title, URL               string
	Duration, PlayedUpTo, PlayingStatus loose
	IsDeleted, Starred                  *bool // Deleted is what it calls archived.
}

// show is the ID of the episode's show, or "".
func (e episode) show() string {
	if show := strings.ToLower(cmp.Or(e.PodcastUUID, e.Podcast)); episodeUUID.MatchString(show) {
		return show
	}
	return ""
}

func (e episode) at() time.Time {
	at, _ := time.Parse(time.RFC3339, e.Published)
	return at
}

// with fills in what is missing from another answer about the episode.
func (e episode) with(other episode) episode {
	e.PodcastUUID = cmp.Or(e.show(), other.show())
	e.PodcastTitle = cmp.Or(e.PodcastTitle, other.PodcastTitle)
	e.Title, e.URL = cmp.Or(e.Title, other.Title), cmp.Or(e.URL, other.URL)
	if e.at().IsZero() {
		e.Published = other.Published
	}
	if e.Duration.Value == 0 {
		e.Duration = other.Duration
	}
	for _, each := range []struct{ to, from *loose }{{&e.PlayedUpTo, &other.PlayedUpTo}, {&e.PlayingStatus, &other.PlayingStatus}} {
		if !each.to.Known {
			*each.to = *each.from
		}
	}
	if e.IsDeleted == nil {
		e.IsDeleted = other.IsDeleted
	}
	if e.Starred == nil {
		e.Starred = other.Starred
	}
	return e
}

// readEpisodes reads each episode by itself, so that a wrong one doesn't lose the rest. Whole is false
// when any was left out for that.
func readEpisodes(rows []json.RawMessage) (episodes []episode, whole bool) {
	whole = true
	for _, row := range rows {
		var e episode
		err := json.Unmarshal(row, &e)
		e.UUID = strings.ToLower(cmp.Or(e.UUID, e.Episode))
		if err != nil || !episodeUUID.MatchString(e.UUID) {
			whole = false
		} else if e.show() != userFiles {
			episodes = append(episodes, e)
		}
	}
	return episodes, whole
}

func uuidsOf(episodes []episode) (uuids []string) {
	for _, e := range episodes {
		uuids = append(uuids, e.UUID)
	}
	return uuids
}

// lookUp is what Pocket Casts says of one episode, and whether it has it, which it may not for a show
// that was never followed.
func (p *Service) lookUp(ctx context.Context, uuid string) (e episode, found bool, err error) {
	err = p.call(ctx, "/user/episode", integration.Object{"uuid": uuid}, &e)
	if integration.IsStatus(err, http.StatusNotFound) {
		return episode{}, false, nil
	}
	if err == nil && strings.ToLower(e.UUID) != uuid {
		err = errors.New("/user/episode: another episode, or none, in the answer")
	}
	return e, err == nil, err
}

// take stores episodes and gives the items of those held, by their IDs there. New ones missing something
// are asked about, up to a number each time, and the rest of those wait for the next.
func (p *Service) take(ctx context.Context, episodes []episode) (map[string]int64, error) {
	known, err := p.items(ctx, episodes)
	if err != nil {
		return nil, err
	}
	shows, err := p.store.ShowTitles(ctx)
	if err != nil {
		return nil, err
	}
	for _, e := range episodes {
		if e.show() != "" && e.PodcastTitle != "" {
			shows[e.show()] = e.PodcastTitle
		}
	}
	asked := 0
	for _, e := range episodes {
		looked := false
		if _, ok := known[e.UUID]; !ok {
			if e.Title == "" || e.at().IsZero() || e.show() == "" || cmp.Or(e.PodcastTitle, shows[e.show()]) == "" {
				if asked == askAtOnce {
					continue
				}
				asked++
				more, _, err := p.lookUp(ctx, e.UUID)
				if isDown(err) || ctx.Err() != nil {
					return nil, err
				} else if err != nil {
					log.Printf("Pocket Casts: %v", err)
				}
				looked = true
				if e = e.with(more); e.show() != "" && e.PodcastTitle != "" {
					shows[e.show()] = e.PodcastTitle
				}
			}
			if e.Title == "" {
				continue
			}
		}
		if err := p.keep(ctx, e, cmp.Or(e.PodcastTitle, shows[e.show()]), looked); err != nil {
			return nil, err
		}
	}
	return p.items(ctx, episodes)
}

// keep stores an episode with its show's title, or adds to what is known of one.
func (p *Service) keep(ctx context.Context, e episode, show string, looked bool) error {
	return p.store.KeepEpisode(ctx, store.Episode{
		ID: e.UUID, Title: e.Title, Show: e.show(), ShowTitle: show, At: e.at(), Length: e.Duration.Value, Audio: e.URL,
		Position: e.PlayedUpTo.Value, Placed: e.PlayedUpTo.Known, Grace: integration.Settles, Asked: looked,
	})
}

// items are the IDs of the items for the episodes that are held, by their IDs there.
func (p *Service) items(ctx context.Context, episodes []episode) (map[string]int64, error) {
	return p.store.EpisodeItems(ctx, uuidsOf(episodes))
}

// hearEpisodes takes in which episodes were played, starred and archived, where the answer says so. One in
// progress isn't played, and one that is played or not started isn't in progress.
func (p *Service) hearEpisodes(ctx context.Context, ids map[string]int64, episodes []episode) error {
	archived, played, progress, starred := map[int64]int{}, map[int64]int{}, map[int64]int{}, map[int64]int{}
	for _, e := range episodes {
		id, ok := ids[e.UUID]
		if !ok {
			continue
		}
		if s := e.PlayingStatus.Value; s >= statusUnplayed && s <= statusPlayed {
			played[id] = 0
			if s == statusPlayed {
				played[id] = 1
			}
			if s != statusInProgress {
				progress[id] = 0
			}
		}
		for _, each := range []struct {
			said   *bool
			values map[int64]int
		}{{e.IsDeleted, archived}, {e.Starred, starred}} {
			if each.said != nil {
				each.values[id] = 0
				if *each.said {
					each.values[id] = 1
				}
			}
		}
	}
	for _, each := range []struct {
		kind   string
		values map[int64]int
	}{{"archived", archived}, {"played", played}, {"progress", progress}, {"starred", starred}} {
		if _, err := p.store.Hear(ctx, each.kind, integration.Settles, each.values); err != nil {
			return err
		}
	}
	return nil
}

// askEpisodes takes in the states of the episodes whose turn it is, as an episode can also be marked as
// played, or not, without being listened to.
func (p *Service) askEpisodes(ctx context.Context) error {
	items, err := p.store.ToAsk(ctx, askEvery, askFor, askAtOnce)
	if err != nil {
		return err
	}
	var failed error
	for _, i := range items {
		e, found, err := p.lookUp(ctx, i.ExternalID)
		if isDown(err) || ctx.Err() != nil {
			return errors.Join(failed, err)
		}
		if failed = errors.Join(failed, err); found {
			e = episode{UUID: i.ExternalID}.with(e)
			if err := p.keep(ctx, e, e.PodcastTitle, true); err != nil {
				return err
			}
			if err := p.hearEpisodes(ctx, map[string]int64{i.ExternalID: i.ID}, []episode{e}); err != nil {
				return err
			}
		}
		if err := p.store.Asked(ctx, i.ID); err != nil {
			return err
		}
	}
	return failed
}
