package pocketcasts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
)

// Start keeps Podcasts and Queue in step with Pocket Casts in the background.
func (p *Service) Start(ctx context.Context) { go p.run(ctx) }

func (p *Service) run(ctx context.Context) {
	for {
		if p.Everything() {
			p.Reset()
		}
		if p.Connected(ctx) {
			reading := integration.Due(p.due.upNext, every)
			err := p.Sync(ctx)
			if ctx.Err() != nil {
				return
			}
			if errors.Is(err, errConnect) {
				p.Reset() // Everything is read again once it is connected.
			}
			if err != nil {
				log.Printf("Pocket Casts: %v", err)
			}
			// One cut short by Disconnect didn't fail.
			if (reading || err != nil) && (p.Connected(ctx) || errors.Is(err, errConnect)) {
				p.Note(every, err)
			}
		}
		if !p.Wait(ctx, integration.Until(p.due.upNext, every)) {
			return
		}
	}
}

// Reset has everything read the next time.
func (p *Service) Reset() {
	p.due = readings{}
	p.ListSync.Reset()
}

// Reports is its status for the footer.
func (p *Service) Reports() []integration.Status { return []integration.Status{p.Status()} }

// readings are when each part but the lists was last read.
type readings struct{ fresh, history, progress, shows, starred, upNext time.Time }

// Sync reads what is due, then sends the presses. One part failing doesn't stop the rest,
// unless Pocket Casts can't be asked at all.
func (p *Service) Sync(ctx context.Context) error {
	due := &p.due
	// An episode already in Up Next would move to its end if it were added again, so that is read first.
	adding, err := p.store.AddsToUpNext(ctx)
	if err != nil {
		return err
	}
	read := func(at *time.Time, every time.Duration, now bool, run func() error) func() error {
		return func() error {
			if !now && !integration.Due(*at, every) {
				return nil
			}
			err := run()
			if err == nil {
				*at = time.Now()
			}
			return err
		}
	}
	known := false
	var failed error
	for _, step := range []func() error{
		read(&due.fresh, newEvery, false, func() error { return p.readNewEpisodes(ctx) }),
		read(&due.upNext, every, adding, func() error {
			err := p.readUpNext(ctx)
			known = err == nil
			return err
		}),
		read(&due.progress, every, false, func() error { return p.readInProgress(ctx) }),
		read(&due.shows, newEvery, false, func() error { return p.readShows(ctx) }),
		func() error { return p.ListSync.Sync(ctx) },
		read(&due.starred, newEvery, false, func() error { return p.readStarred(ctx) }),
		read(&due.history, every, false, func() error { return p.readHistory(ctx) }),
		func() error { return p.sendEpisodes(ctx, known) },
		func() error { return p.askEpisodes(ctx) },
	} {
		err := step()
		failed = errors.Join(failed, err)
		if isDown(err) || ctx.Err() != nil {
			break
		}
	}
	return failed
}

// readNewEpisodes stores the new episodes of the shows followed. One that is no longer among them may
// have been played, which only its own state says.
func (p *Service) readNewEpisodes(ctx context.Context) error {
	var answer struct {
		Episodes []json.RawMessage
		Total    loose
	}
	if err := p.call(ctx, "/user/new_releases", integration.Object{}, &answer); err != nil {
		return err
	}
	if answer.Episodes == nil {
		return errors.New("/user/new_releases: no episodes in the answer")
	}
	episodes, whole := readEpisodes(answer.Episodes)
	if !whole {
		log.Print("Pocket Casts: /user/new_releases: left out episodes that couldn't be read")
	}
	ids, err := p.take(ctx, episodes)
	if err != nil {
		return err
	}
	if err := p.hearEpisodes(ctx, ids, episodes); err != nil {
		return err
	}
	if len(ids) == 0 || !whole || answer.Total.Known && answer.Total.Value > int64(len(answer.Episodes)) {
		return nil
	}
	var fresh []int64
	for _, id := range ids {
		fresh = append(fresh, id)
	}
	return p.store.SetFresh(ctx, fresh)
}

// readInProgress takes in which episodes were started and not finished. One no longer among them may have been
// played or archived, which only its own state says. An empty or partial answer takes none out.
func (p *Service) readInProgress(ctx context.Context) error {
	var answer struct {
		Episodes []json.RawMessage
		Total    loose
	}
	if err := p.call(ctx, "/user/in_progress", integration.Object{}, &answer); err != nil {
		return err
	}
	if answer.Episodes == nil {
		return errors.New("/user/in_progress: no episodes in the answer")
	}
	episodes, whole := readEpisodes(answer.Episodes)
	if !whole {
		log.Print("Pocket Casts: /user/in_progress: left out episodes that couldn't be read")
	}
	ids, err := p.take(ctx, episodes)
	if err != nil {
		return err
	}
	if err := p.hearEpisodes(ctx, ids, episodes); err != nil {
		return err
	}
	values := map[int64]int{}
	for _, e := range episodes {
		if id, held := ids[e.UUID]; held {
			values[id] = 0
			if !e.PlayingStatus.Known || e.PlayingStatus.Value == statusInProgress {
				values[id] = 1
			}
		}
	}
	missing, err := p.lacking(ctx, "progress", values)
	if err != nil {
		return err
	}
	since := time.Hour // It is still there for the next reading, so it isn't asked about each time.
	if whole && len(episodes) > 0 && !(answer.Total.Known && answer.Total.Value > int64(len(answer.Episodes))) {
		since = 0
		for _, id := range missing {
			values[id] = 0
		}
	}
	if err := p.store.AskSoon(ctx, since, missing); err != nil {
		return err
	}
	_, err = p.store.Hear(ctx, "progress", integration.Settles, values)
	return err
}

// readShows takes in which shows are followed. Files the reader uploaded aren't one with a page.
func (p *Service) readShows(ctx context.Context) error {
	var answer struct{ Podcasts []json.RawMessage }
	if err := p.call(ctx, "/user/podcast/list", integration.Object{"v": 1}, &answer); err != nil {
		return err
	}
	if answer.Podcasts == nil {
		return errors.New("/user/podcast/list: no podcasts in the answer")
	}
	var shows []store.Follow
	whole := true
	for _, row := range answer.Podcasts {
		var show struct{ UUID, Title string }
		json.Unmarshal(row, &show) // One with a wrong title still has its ID.
		if show.UUID = strings.ToLower(show.UUID); !episodeUUID.MatchString(show.UUID) {
			whole = false
		} else if show.UUID != userFiles {
			shows = append(shows, store.Follow{ID: show.UUID, Title: strings.TrimSpace(show.Title)})
		}
	}
	if !whole {
		log.Print("Pocket Casts: /user/podcast/list: left out shows that couldn't be read")
	}
	return p.store.SetFollows(ctx, "podcast", shows, whole)
}

// readUpNext takes in what was added to Up Next or left it. Nothing says how many it should hold, so an
// empty answer clears nothing: an episode that was played leaves Queue once its own state says so.
func (p *Service) readUpNext(ctx context.Context) error {
	var answer struct {
		Episodes       json.RawMessage
		EpisodeSync    []json.RawMessage
		Order          []string
		ServerModified loose
	}
	if err := p.call(ctx, "/up_next/list", integration.Object{"model": "webplayer", "serverModified": 0, "showPlayStatus": true, "version": 2}, &answer); err != nil {
		return err
	}
	rows, whole, err := upNextRows(answer.Episodes, answer.Order)
	if err != nil {
		return err
	}
	episodes, readable := readEpisodes(rows)
	states, _ := readEpisodes(answer.EpisodeSync)
	for n, e := range episodes {
		if at := slices.IndexFunc(states, func(s episode) bool { return s.UUID == e.UUID }); at >= 0 {
			episodes[n] = e.with(states[at])
		}
	}
	ids, err := p.take(ctx, episodes)
	if err != nil {
		return err
	}

	stamp := answer.ServerModified.Value
	whole = whole && readable && len(rows) > 0 && stamp > 0 && !(stamp == p.upNextStamp && len(rows) < p.upNextSize)
	values := map[int64]int{}
	for _, id := range ids {
		values[id] = 1
	}
	missing, err := p.lacking(ctx, "upnext", values)
	if err != nil {
		return err
	}
	since := time.Hour // It is still there for the next reading, so it isn't asked about each time.
	if whole {
		p.upNextStamp, p.upNextSize, since = stamp, len(rows), 0
		for _, id := range missing {
			values[id] = 0
		}
	} else if len(missing) > 0 {
		log.Print("Pocket Casts: kept Queue as it is, as the answer had none or only part of Up Next")
	}
	if err := p.store.AskSoon(ctx, since, missing); err != nil {
		return err
	}
	if _, err := p.store.Hear(ctx, "upnext", integration.Settles, values); err != nil {
		return err
	}
	return p.hearEpisodes(ctx, ids, episodes)
}

// upNextRows are Up Next's episodes, which are in a list, or by their IDs, with or without a list of those
// beside them. Whole is false when one there has nothing said of it.
func upNextRows(content json.RawMessage, order []string) (rows []json.RawMessage, whole bool, err error) {
	content = bytes.TrimSpace(content)
	if json.Unmarshal(content, &rows) == nil && rows != nil {
		return rows, true, nil
	}
	var byID map[string]map[string]any
	if json.Unmarshal(content, &byID) != nil || byID == nil {
		return nil, false, errors.New("/up_next/list: no episodes in the answer")
	}
	if order == nil {
		order = slices.Sorted(maps.Keys(byID))
	}
	whole = len(byID) == len(order)
	for _, uuid := range order {
		row := byID[uuid]
		if row == nil {
			whole, row = false, map[string]any{}
		}
		row["uuid"] = uuid
		encoded, err := json.Marshal(row)
		if err != nil {
			return nil, false, err
		}
		rows = append(rows, encoded)
	}
	return rows, whole, nil
}

// lacking are the items it last said had something, but for those given.
func (p *Service) lacking(ctx context.Context, kind string, but map[int64]int) ([]int64, error) {
	heard, err := p.store.Heard(ctx, kind)
	return slices.DeleteFunc(heard, func(id int64) bool {
		_, ok := but[id]
		return ok
	}), err
}

// readStarred saves the starred episodes held here. One that is no longer listed stays saved until its own state
// says that it isn't starred.
func (p *Service) readStarred(ctx context.Context) error {
	var answer struct{ Episodes []json.RawMessage }
	if err := p.call(ctx, "/user/starred", integration.Object{}, &answer); err != nil {
		return err
	}
	if answer.Episodes == nil {
		return errors.New("/user/starred: no episodes in the answer")
	}
	episodes, _ := readEpisodes(answer.Episodes)
	ids, err := p.items(ctx, episodes)
	if err != nil {
		return err
	}
	values := map[int64]int{}
	for _, id := range ids {
		values[id] = 1
	}
	missing, err := p.lacking(ctx, "starred", values)
	if err != nil {
		return err
	}
	if err := p.store.AskSoon(ctx, time.Hour, missing); err != nil {
		return err
	}
	if _, err := p.store.Hear(ctx, "starred", integration.Settles, values); err != nil {
		return err
	}
	return p.store.KeepStars(ctx)
}

// readHistory takes in how far the reader is in the episodes held here, and which were played, among those last
// listened to. Being there doesn't mean that one was, and leaving it doesn't mean anything.
func (p *Service) readHistory(ctx context.Context) error {
	var answer struct{ Episodes []json.RawMessage }
	if err := p.call(ctx, "/user/history", integration.Object{}, &answer); err != nil {
		return err
	}
	if answer.Episodes == nil {
		return errors.New("/user/history: no episodes in the answer")
	}
	episodes, _ := readEpisodes(answer.Episodes)
	ids, err := p.items(ctx, episodes)
	if err != nil {
		return err
	}
	for _, e := range episodes {
		if _, held := ids[e.UUID]; held {
			if err := p.keep(ctx, e, e.PodcastTitle, false); err != nil {
				return err
			}
		}
	}
	return p.hearEpisodes(ctx, ids, episodes)
}

// sendEpisodes sends the presses one episode at a time. None is added to Up Next unless what it holds
// was just read.
func (p *Service) sendEpisodes(ctx context.Context, known bool) error {
	presses, err := p.store.Presses(ctx, "played", "position", "starred", "upnext")
	if err != nil {
		return err
	}
	var failed error
	for _, press := range presses {
		if !press.Held {
			if press.Kind == "upnext" && press.Value == 1 && !known {
				continue
			}
			i, err := p.store.Item(ctx, press.Item)
			if err != nil {
				return err
			}
			if err = p.sendEpisode(ctx, press, i); isDown(err) || ctx.Err() != nil {
				return errors.Join(failed, err)
			}
			if errors.Is(err, errUnsendable) || integration.IsStatus(err, http.StatusBadRequest) || integration.IsStatus(err, http.StatusNotFound) || integration.IsStatus(err, http.StatusUnprocessableEntity) {
				// It would be refused again. The press still counts here.
				log.Printf("Pocket Casts: %v", err)
				err = p.store.Drop(ctx, press)
				if err == nil && press.Kind == "upnext" && press.Value == 1 {
					err = p.store.Refuse(ctx, store.QueueOwn, i.URL, false)
				}
				if err != nil {
					return err
				}
				continue
			}
			if err != nil {
				failed = errors.Join(failed, err)
				continue
			}
			if press.Kind == "upnext" {
				if err := p.store.Accept(ctx, i.URL); err != nil {
					return err
				}
			}
		}
		if err := p.store.Told(ctx, press); err != nil {
			return err
		}
	}
	return failed
}

func (p *Service) sendEpisode(ctx context.Context, press store.Press, i store.Item) error {
	switch press.Kind {
	case "position":
		if i.Show == "" {
			return errUnsendable
		}
		length := int64(i.Length)
		if int64(press.Value) >= length && i.Watch != "watched" {
			length = 0 // With its ads, the audio can be longer than its show says.
		}
		return p.updateEpisode(ctx, i, i.Show, int64(press.Value), length, i.Watch == "watched")
	case "starred":
		if i.Show == "" {
			return errUnsendable
		}
		return p.call(ctx, "/sync/update_episode_star", integration.Object{"podcast": i.Show, "star": press.Value == 1, "uuid": i.ExternalID}, nil)
	case "upnext":
		if press.Value == 0 {
			return p.call(ctx, "/up_next/remove", integration.Object{"uuids": []string{i.ExternalID}, "version": 2}, nil)
		}
	}
	e, found, err := p.lookUp(ctx, i.ExternalID)
	if err != nil {
		return err
	}
	audio, position, ours, err := p.store.Playback(ctx, i.ID, integration.Settles)
	if err != nil {
		return err
	}
	if !found || ours { // Its answer can still have the position from before.
		e.PlayedUpTo = loose{true, position}
	}
	e = e.with(episode{
		Duration: loose{true, int64(i.Length)}, Podcast: i.Show, Published: i.At.UTC().Format(time.RFC3339), Title: i.Title, URL: audio,
	})
	if e.show() == "" {
		return errUnsendable
	}
	if press.Kind == "upnext" {
		if e.URL == "" {
			return errUnsendable
		}
		return p.call(ctx, "/up_next/play_last", integration.Object{"episode": integration.Object{
			"podcast": e.show(), "published": e.Published, "title": e.Title, "url": e.URL, "uuid": i.ExternalID,
		}, "version": 2}, nil)
	}

	if !e.PlayedUpTo.Known {
		return errors.New("/user/episode: no position in the answer, so whether it was played is still to be sent")
	}
	if e.PlayingStatus.Known && (e.PlayingStatus.Value == statusPlayed) == (press.Value == 1) {
		return nil // It is so there already.
	}
	return p.updateEpisode(ctx, i, e.show(), e.PlayedUpTo.Value, e.Duration.Value, press.Value == 1)
}

// updateEpisode sends how far the reader is in an episode, and whether they played it.
func (p *Service) updateEpisode(ctx context.Context, i store.Item, show string, position, length int64, played bool) error {
	status := statusUnplayed
	if played {
		status = statusPlayed
	} else if position > 0 && (length == 0 || position < length) {
		status = statusInProgress
	}
	update := integration.Object{"podcast": show, "position": position, "status": status, "uuid": i.ExternalID}
	if length > 0 {
		update["duration"] = length
	}
	return p.call(ctx, "/sync/update_episode", update, nil)
}
