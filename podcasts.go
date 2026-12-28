package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

const (
	inPodcasts = `(SELECT url FROM ` + held + ` JOIN lists ON lists.id = list_id WHERE service = 'podcast')`
	// episodeURL opens the app on a phone.
	episodeURL = "https://pca.st/episode/"
)

// episode is what Pocket Casts says of one. Its show's ID has either name, and a playlist has names of
// its own for both.
type episode struct {
	UUID, Episode                       string
	Podcast, PodcastUUID, PodcastTitle  string
	Published, Title, URL               string
	Duration, PlayedUpTo, PlayingStatus loose
	Starred                             *bool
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

// syncPodcasts keeps Podcasts and Queue in step with Pocket Casts.
func (a *app) syncPodcasts(ctx context.Context) {
	var due podcastReadings
	for {
		if a.podcasts.connected(ctx) {
			reading := time.Since(due.upNext) >= readEvery["podcast"]
			err := a.syncPodcastsOnce(ctx, &due)
			if ctx.Err() != nil {
				return
			}
			if errors.Is(err, errConnect) {
				due = podcastReadings{} // Everything is read again once it is connected.
			}
			if err != nil {
				log.Printf("Pocket Casts: %v", err)
			}
			if reading || err != nil {
				a.note("Pocket Casts", readEvery["podcast"], err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-a.podcasts.kick:
		case <-time.After(until(due.upNext, readEvery["podcast"])):
		}
	}
}

// podcastReadings are when each part was last read.
type podcastReadings struct{ fresh, history, lists, shows, starred, upNext time.Time }

// syncPodcastsOnce reads what is due, then sends the presses. One part failing doesn't stop the rest,
// unless Pocket Casts can't be asked at all.
func (a *app) syncPodcastsOnce(ctx context.Context, due *podcastReadings) error {
	// An episode already in Up Next would move to its end if it were added again, so that is read first.
	var adding bool
	if err := a.store.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM unsent JOIN items ON id = item_id WHERE kind = 'upnext' AND watch = 'later')`).Scan(&adding); err != nil {
		return err
	}
	read := func(at *time.Time, every time.Duration, now bool, run func() error) func() error {
		return func() error {
			if !now && time.Since(*at) < every {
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
		read(&due.fresh, newEvery, false, func() error { return a.readNewEpisodes(ctx) }),
		read(&due.upNext, readEvery["podcast"], adding, func() error {
			err := a.readUpNext(ctx)
			known = err == nil
			return err
		}),
		read(&due.shows, newEvery, false, func() error { return a.readShows(ctx) }),
		func() error { return a.syncLists(ctx, "podcast", &podcastLists{app: a}, &due.lists) },
		read(&due.starred, newEvery, false, func() error { return a.readStarred(ctx) }),
		read(&due.history, readEvery["podcast"], false, func() error { return a.readHistory(ctx) }),
		func() error { return a.sendEpisodes(ctx, known) },
		func() error { return a.askEpisodes(ctx) },
	} {
		err := step()
		failed = errors.Join(failed, err)
		if isDown(err) || ctx.Err() != nil {
			break
		}
	}
	return failed
}

// isDown is whether Pocket Casts can't be asked anything for now.
func isDown(err error) bool {
	var unreached *url.Error
	return errors.As(err, &unreached) || errors.Is(err, errConnect) || errors.Is(err, errPaused) || isStatus(err, http.StatusTooManyRequests)
}

// lookUp is what Pocket Casts says of one episode, and whether it has it, which it may not for a show
// that was never followed.
func (a *app) lookUp(ctx context.Context, uuid string) (e episode, found bool, err error) {
	err = a.podcasts.call(ctx, "/user/episode", object{"uuid": uuid}, &e)
	if isStatus(err, http.StatusNotFound) {
		return episode{}, false, nil
	}
	if err == nil && strings.ToLower(e.UUID) != uuid {
		err = errors.New("/user/episode: another episode, or none, in the answer")
	}
	return e, err == nil, err
}

// take stores episodes and gives the items of those held, by their IDs there. New ones missing something
// are asked about, up to a number each time, and the rest of those wait for the next.
func (a *app) take(ctx context.Context, episodes []episode) (map[string]int64, error) {
	known, err := a.episodeItems(ctx, episodes)
	if err != nil {
		return nil, err
	}
	shows := map[string]string{} // Their titles.
	rows, err := a.store.db.QueryContext(ctx, `SELECT DISTINCT show, section FROM episodes JOIN items ON id = item_id WHERE section != ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var show, title string
		if err := rows.Scan(&show, &title); err != nil {
			return nil, err
		}
		shows[show] = title
	}
	if err := rows.Err(); err != nil {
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
				more, _, err := a.lookUp(ctx, e.UUID)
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
		if err := a.keepEpisode(ctx, e, cmp.Or(e.PodcastTitle, shows[e.show()]), looked); err != nil {
			return nil, err
		}
	}
	return a.episodeItems(ctx, episodes)
}

// keepEpisode stores an episode, or adds to what is known of one. One whose length isn't known yet is
// asked about later, unless it just was.
func (a *app) keepEpisode(ctx context.Context, e episode, show string, looked bool) error {
	at, asked := e.at(), time.Now().Unix()
	if at.IsZero() {
		at = time.Now()
	}
	if e.Duration.Value == 0 && !looked {
		asked = 0
	}
	link := episodeURL + e.UUID
	return a.store.together(ctx, func(exec execute) error {
		if _, err := exec(`INSERT INTO items (source, external_id, title, url, discussion_url, section, points, comments, picture, at) VALUES ('podcast', ?, ?, ?, '', ?, 0, 0, '', ?)
			ON CONFLICT (source, external_id) DO UPDATE SET title = CASE excluded.title WHEN '' THEN title ELSE excluded.title END,
			section = CASE excluded.section WHEN '' THEN section ELSE excluded.section END`, e.UUID, e.Title, link, show, at.Unix()); err != nil {
			return err
		}
		_, err := exec(`INSERT INTO episodes (item_id, show, length, position, audio, asked) SELECT id, ?2, ?3, ?4, ?5, ?6 FROM items WHERE source = 'podcast' AND external_id = ?1
			ON CONFLICT (item_id) DO UPDATE SET show = CASE excluded.show WHEN '' THEN show ELSE excluded.show END,
			length = CASE excluded.length WHEN 0 THEN length ELSE excluded.length END,
			position = CASE WHEN ?7 THEN excluded.position ELSE position END,
			audio = CASE excluded.audio WHEN '' THEN audio ELSE excluded.audio END`,
			e.UUID, e.show(), e.Duration.Value, e.PlayedUpTo.Value, e.URL, asked, e.PlayedUpTo.Known)
		return err
	})
}

// episodeItems are the items of the episodes that are held, by their IDs at Pocket Casts.
func (a *app) episodeItems(ctx context.Context, episodes []episode) (map[string]int64, error) {
	var uuids []string
	for _, e := range episodes {
		uuids = append(uuids, e.UUID)
	}
	encoded, err := json.Marshal(uuids)
	if err != nil {
		return nil, err
	}
	rows, err := a.store.db.QueryContext(ctx, `SELECT external_id, id FROM items WHERE source = 'podcast' AND external_id IN (SELECT value FROM json_each(?))`, string(encoded))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := map[string]int64{}
	for rows.Next() {
		var uuid string
		var id int64
		if err := rows.Scan(&uuid, &id); err != nil {
			return nil, err
		}
		ids[uuid] = id
	}
	return ids, rows.Err()
}

// hearEpisodes takes in which episodes were played and starred, where the answer says so. One in progress
// isn't played.
func (a *app) hearEpisodes(ctx context.Context, ids map[string]int64, episodes []episode) error {
	played, starred := map[int64]int{}, map[int64]int{}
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
		}
		if e.Starred != nil {
			starred[id] = 0
			if *e.Starred {
				starred[id] = 1
			}
		}
	}
	_, err := a.store.hear(ctx, "played", settles, played)
	if err == nil {
		_, err = a.store.hear(ctx, "starred", settles, starred)
	}
	return err
}

// askSoon has the episodes' own states asked for with the next, unless that was done lately.
func (a *app) askSoon(ctx context.Context, unless time.Duration, ids []int64) error {
	encoded, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	return a.store.exec(ctx, `UPDATE episodes SET asked = 0 WHERE asked <= ? AND item_id IN (SELECT value FROM json_each(?))`, time.Now().Add(-unless).Unix(), string(encoded))
}

// readNewEpisodes stores the new episodes of the shows followed. One that is no longer among them may
// have been played, which only its own state says.
func (a *app) readNewEpisodes(ctx context.Context) error {
	var answer struct {
		Episodes []json.RawMessage
		Total    loose
	}
	if err := a.podcasts.call(ctx, "/user/new_releases", object{}, &answer); err != nil {
		return err
	}
	if answer.Episodes == nil {
		return errors.New("/user/new_releases: no episodes in the answer")
	}
	episodes, whole := readEpisodes(answer.Episodes)
	if !whole {
		log.Print("Pocket Casts: /user/new_releases: left out episodes that couldn't be read")
	}
	ids, err := a.take(ctx, episodes)
	if err != nil {
		return err
	}
	if err := a.hearEpisodes(ctx, ids, episodes); err != nil {
		return err
	}
	if len(ids) == 0 || !whole || answer.Total.Known && answer.Total.Value > int64(len(answer.Episodes)) {
		return nil
	}
	var fresh []int64
	for _, id := range ids {
		fresh = append(fresh, id)
	}
	encoded, err := json.Marshal(fresh)
	if err != nil {
		return err
	}
	return a.store.together(ctx, func(exec execute) error {
		if _, err := exec(`UPDATE episodes SET fresh = 0, asked = 0 WHERE fresh = 1 AND item_id NOT IN (SELECT value FROM json_each(?))`, string(encoded)); err != nil {
			return err
		}
		_, err := exec(`UPDATE episodes SET fresh = 1 WHERE item_id IN (SELECT value FROM json_each(?))`, string(encoded))
		return err
	})
}

// readShows takes in which shows are followed. Files the reader uploaded aren't one with a page.
func (a *app) readShows(ctx context.Context) error {
	var answer struct{ Podcasts []json.RawMessage }
	if err := a.podcasts.call(ctx, "/user/podcast/list", object{"v": 1}, &answer); err != nil {
		return err
	}
	if answer.Podcasts == nil {
		return errors.New("/user/podcast/list: no podcasts in the answer")
	}
	var shows []follow
	whole := true
	for _, row := range answer.Podcasts {
		var show struct{ UUID, Title string }
		json.Unmarshal(row, &show) // One with a wrong title still has its ID.
		if show.UUID = strings.ToLower(show.UUID); !episodeUUID.MatchString(show.UUID) {
			whole = false
		} else if show.UUID != userFiles {
			shows = append(shows, follow{show.UUID, strings.TrimSpace(show.Title)})
		}
	}
	if !whole {
		log.Print("Pocket Casts: /user/podcast/list: left out shows that couldn't be read")
	}
	return a.store.setFollows(ctx, "podcast", shows, whole)
}

// readUpNext takes in what was added to Up Next or left it. Nothing says how many it should hold, so an
// empty answer clears nothing: an episode that was played leaves Queue once its own state says so.
func (a *app) readUpNext(ctx context.Context) error {
	var answer struct {
		Episodes       json.RawMessage
		EpisodeSync    []json.RawMessage
		Order          []string
		ServerModified loose
	}
	if err := a.podcasts.call(ctx, "/up_next/list", object{"model": "webplayer", "serverModified": 0, "showPlayStatus": true, "version": 2}, &answer); err != nil {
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
	ids, err := a.take(ctx, episodes)
	if err != nil {
		return err
	}

	p, stamp := a.podcasts, answer.ServerModified.Value
	whole = whole && readable && len(rows) > 0 && stamp > 0 && !(stamp == p.upNextStamp && len(rows) < p.upNextSize)
	values := map[int64]int{}
	for _, id := range ids {
		values[id] = 1
	}
	missing, err := a.synced(ctx, "upnext", values)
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
	if err := a.askSoon(ctx, since, missing); err != nil {
		return err
	}
	if _, err := a.store.hear(ctx, "upnext", settles, values); err != nil {
		return err
	}
	return a.hearEpisodes(ctx, ids, episodes)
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

// synced are the items a service last said had something, but for those given.
func (a *app) synced(ctx context.Context, kind string, but map[int64]int) ([]int64, error) {
	rows, err := a.store.db.QueryContext(ctx, `SELECT item_id FROM synced WHERE kind = ? AND value = 1`, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		if _, ok := but[id]; !ok {
			ids = append(ids, id)
		}
	}
	return ids, rows.Err()
}

// readStarred takes in the stars of episodes held here. One that is no longer listed keeps its like until
// its own state says that it isn't starred.
func (a *app) readStarred(ctx context.Context) error {
	var answer struct{ Episodes []json.RawMessage }
	if err := a.podcasts.call(ctx, "/user/starred", object{}, &answer); err != nil {
		return err
	}
	if answer.Episodes == nil {
		return errors.New("/user/starred: no episodes in the answer")
	}
	episodes, _ := readEpisodes(answer.Episodes)
	ids, err := a.episodeItems(ctx, episodes)
	if err != nil {
		return err
	}
	values := map[int64]int{}
	for _, id := range ids {
		values[id] = 1
	}
	missing, err := a.synced(ctx, "starred", values)
	if err != nil {
		return err
	}
	if err := a.askSoon(ctx, time.Hour, missing); err != nil {
		return err
	}
	_, err = a.store.hear(ctx, "starred", settles, values)
	return err
}

// readHistory takes in which of the episodes held here were played, among those last listened to. Being
// there doesn't mean that one was, and leaving it doesn't mean anything.
func (a *app) readHistory(ctx context.Context) error {
	var answer struct{ Episodes []json.RawMessage }
	if err := a.podcasts.call(ctx, "/user/history", object{}, &answer); err != nil {
		return err
	}
	if answer.Episodes == nil {
		return errors.New("/user/history: no episodes in the answer")
	}
	episodes, _ := readEpisodes(answer.Episodes)
	ids, err := a.episodeItems(ctx, episodes)
	if err != nil {
		return err
	}
	return a.hearEpisodes(ctx, ids, episodes)
}

// askEpisodes takes in the states of the episodes whose turn it is, as an episode can also be marked as
// played, or not, without being listened to.
func (a *app) askEpisodes(ctx context.Context) error {
	items, err := a.store.items(ctx, `id IN (SELECT id FROM items JOIN episodes ON item_id = id WHERE source = 'podcast'
		AND (asked = 0 OR asked < ? AND (at > ? OR watch = 'later' OR url IN `+inPodcasts+`)) ORDER BY asked, at DESC LIMIT ?)`,
		time.Now().Add(-askEvery).Unix(), time.Now().Add(-askFor).Unix(), askAtOnce)
	if err != nil {
		return err
	}
	var failed error
	for _, i := range items {
		e, found, err := a.lookUp(ctx, i.ExternalID)
		if isDown(err) || ctx.Err() != nil {
			return errors.Join(failed, err)
		}
		if failed = errors.Join(failed, err); found {
			e = episode{UUID: i.ExternalID}.with(e)
			if err := a.keepEpisode(ctx, e, e.PodcastTitle, true); err != nil {
				return err
			}
			if err := a.hearEpisodes(ctx, map[string]int64{i.ExternalID: i.ID}, []episode{e}); err != nil {
				return err
			}
		}
		if err := a.store.exec(ctx, `UPDATE episodes SET asked = ? WHERE item_id = ?`, time.Now().Unix(), i.ID); err != nil {
			return err
		}
	}
	return failed
}

// sendEpisodes sends the presses one episode at a time. None is added to Up Next unless what it holds
// was just read.
func (a *app) sendEpisodes(ctx context.Context, known bool) error {
	presses, err := a.store.presses(ctx, "played", "starred", "upnext")
	if err != nil {
		return err
	}
	var failed error
	for _, p := range presses {
		if !p.Held {
			if p.Kind == "upnext" && p.Value == 1 && !known {
				continue
			}
			i, err := a.store.item(ctx, p.Item)
			if err != nil {
				return err
			}
			if err = a.sendEpisode(ctx, p, i); isDown(err) || ctx.Err() != nil {
				return errors.Join(failed, err)
			}
			if errors.Is(err, errUnsendable) || isStatus(err, http.StatusBadRequest) || isStatus(err, http.StatusNotFound) || isStatus(err, http.StatusUnprocessableEntity) {
				// It would be refused again. The press still counts here.
				log.Printf("Pocket Casts: %v", err)
				err = a.store.exec(ctx, `DELETE FROM unsent WHERE number = ?`, p.Number)
				if err == nil && p.Kind == "upnext" && p.Value == 1 {
					err = a.store.refuse(ctx, 0, i.URL, errRefused)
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
			if p.Kind == "upnext" {
				if err := a.store.exec(ctx, `DELETE FROM refusals WHERE list_id = 0 AND url = ?`, i.URL); err != nil {
					return err
				}
			}
		}
		if err := a.store.told(ctx, p); err != nil {
			return err
		}
	}
	return failed
}

func (a *app) sendEpisode(ctx context.Context, p press, i item) error {
	switch p.Kind {
	case "starred":
		if i.Show == "" {
			return errUnsendable
		}
		return a.podcasts.call(ctx, "/sync/update_episode_star", object{"podcast": i.Show, "star": p.Value == 1, "uuid": i.ExternalID}, nil)
	case "upnext":
		if p.Value == 0 {
			return a.podcasts.call(ctx, "/up_next/remove", object{"uuids": []string{i.ExternalID}, "version": 2}, nil)
		}
	}
	e, found, err := a.lookUp(ctx, i.ExternalID)
	if err != nil {
		return err
	}
	var audio string
	var position int64
	if err := a.store.db.QueryRowContext(ctx, `SELECT audio, position FROM episodes WHERE item_id = ?`, i.ID).Scan(&audio, &position); err != nil {
		return err
	}
	if !found {
		e.PlayedUpTo = loose{true, position}
	}
	e = e.with(episode{
		Duration: loose{true, int64(i.Length)}, Podcast: i.Show, Published: i.At.UTC().Format(time.RFC3339), Title: i.Title, URL: audio,
	})
	if e.show() == "" {
		return errUnsendable
	}
	if p.Kind == "upnext" {
		if e.URL == "" {
			return errUnsendable
		}
		return a.podcasts.call(ctx, "/up_next/play_last", object{"episode": object{
			"podcast": e.show(), "published": e.Published, "title": e.Title, "url": e.URL, "uuid": i.ExternalID,
		}, "version": 2}, nil)
	}

	if !e.PlayedUpTo.Known {
		return errors.New("/user/episode: no position in the answer, so whether it was played is still to be sent")
	}
	if e.PlayingStatus.Known && (e.PlayingStatus.Value == statusPlayed) == (p.Value == 1) {
		return nil // It is so there already.
	}
	status := statusUnplayed
	if p.Value == 1 {
		status = statusPlayed
	} else if at := e.PlayedUpTo.Value; at > 0 && (e.Duration.Value == 0 || at < e.Duration.Value) {
		status = statusInProgress
	}
	update := object{"podcast": e.show(), "position": e.PlayedUpTo.Value, "status": status, "uuid": i.ExternalID}
	if e.Duration.Value > 0 {
		update["duration"] = e.Duration.Value
	}
	return a.podcasts.call(ctx, "/sync/update_episode", update, nil)
}

// podcastLists are the reader's playlists there, which are only read. Smart ones are left out, as they
// give rules over every episode of every show followed, archived or not, which aren't held here.
type podcastLists struct {
	*app
	found map[string]podcastPlaylist
}

type podcastPlaylist struct {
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

func (p *podcastLists) lists(ctx context.Context) ([]list, error) {
	var answer struct{ Playlists []podcastPlaylist }
	if err := p.podcasts.call(ctx, "/user/playlist/list", object{"m": "mobile", "v": 2}, &answer); err != nil {
		return nil, err
	}
	p.found = map[string]podcastPlaylist{}
	var lists []list
	for _, l := range answer.Playlists {
		remote := strings.ToLower(cmp.Or(l.OriginalUUID, l.UUID))
		if remote == "" {
			return nil, errors.New("/user/playlist/list: a playlist without an ID in the answer")
		}
		if l.Manual && !l.IsDeleted {
			p.found[remote] = l
			lists = append(lists, list{Remote: remote, Title: cmp.Or(l.Title, "Untitled"), Size: -1})
		}
	}
	if len(answer.Playlists) > 0 && len(lists) == 0 {
		// The rest are there, so this isn't an empty answer: the last one was deleted.
		return nil, p.store.exec(ctx, `DELETE FROM lists WHERE service = 'podcast'`)
	}
	return lists, nil
}

func (p *podcastLists) entries(ctx context.Context, remote string) ([]entry, error) {
	l := p.found[remote]
	episodes, whole := readEpisodes(l.Episodes)
	if !whole || l.Episodes == nil || len(l.EpisodeOrder) > len(l.Episodes) {
		return nil, fmt.Errorf("/user/playlist/list: kept %q here, as its episodes were missing or only partly there", l.Title)
	}
	if len(l.Episodes) == 0 && l.EpisodeOrder == nil {
		var held bool
		if err := p.store.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM entries JOIN lists ON id = list_id WHERE service = 'podcast' AND remote_id = ?)`, remote).Scan(&held); err != nil || held {
			return nil, cmp.Or(err, fmt.Errorf("/user/playlist/list: kept %q here, as nothing says that it is empty", l.Title))
		}
	}
	if _, err := p.take(ctx, episodes); err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(append([]string{}, uuidsOf(episodes)...))
	if err != nil {
		return nil, err
	}
	items, err := p.store.items(ctx, `source = 'podcast' AND external_id IN (SELECT value FROM json_each(?))`, string(encoded))
	if err != nil {
		return nil, err
	}
	known := map[string]item{}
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
	var entries []entry
	for _, e := range episodes {
		i, ok := known[e.UUID]
		if !ok {
			i = item{At: e.at(), Title: cmp.Or(e.Title, "Untitled")}
		}
		entries = append(entries, entry{Key: e.UUID, URL: episodeURL + e.UUID, Title: i.Title, Section: i.Section, At: i.At})
	}
	return entries, nil
}

func uuidsOf(episodes []episode) (uuids []string) {
	for _, e := range episodes {
		uuids = append(uuids, e.UUID)
	}
	return uuids
}

// Its playlists are changed only in Pocket Casts, so nothing asks for these.
func (*podcastLists) create(context.Context, string) (string, error) {
	return "", errors.ErrUnsupported
}
func (*podcastLists) rename(context.Context, string, string) error { return errors.ErrUnsupported }
func (*podcastLists) delete(context.Context, string) error         { return errors.ErrUnsupported }
func (*podcastLists) find(context.Context, string, item) (string, error) {
	return "", errors.ErrUnsupported
}
func (*podcastLists) add(context.Context, string, item) (string, error) {
	return "", errors.ErrUnsupported
}
func (*podcastLists) remove(context.Context, string, string, []string) error {
	return errors.ErrUnsupported
}

// upNext is what is in Up Next, the newest first.
func (a *app) upNext(ctx context.Context) ([]item, error) {
	return a.store.items(ctx, `source = 'podcast' AND watch = 'later'`)
}

// listening is every episode in Queue: those in Up Next and in the playlists, each once and the newest
// first.
func (a *app) listening(ctx context.Context) ([]item, error) {
	if !a.podcasts.connected(ctx) {
		return a.upNext(ctx)
	}
	items, err := a.store.items(ctx, `source = 'podcast' AND (watch = 'later' OR url IN `+inPodcasts+`)`)
	if err != nil {
		return nil, err
	}
	// An episode is stored as an item soon after its playlist is read.
	rows, err := a.store.db.QueryContext(ctx, `SELECT url, entries.title, section, MAX(at) FROM entries JOIN lists ON lists.id = list_id
		WHERE service = 'podcast' AND url NOT IN (SELECT url FROM items WHERE source = 'podcast') GROUP BY url`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		i := item{Source: "podcast"}
		var at int64
		if err := rows.Scan(&i.URL, &i.Title, &i.Section, &at); err != nil {
			return nil, err
		}
		i.At = time.Unix(at, 0)
		items = append(items, i)
	}
	newest(items)
	return items, rows.Err()
}

// podcastPlaces are Up Next and then the playlists.
func (a *app) podcastPlaces(ctx context.Context, v view, lists []list) ([]place, error) {
	items, err := a.upNext(ctx)
	if err != nil {
		return nil, err
	}
	next := place{option: option{"Up Next", view{Source: "upnext", Sort: v.Sort}.address(), v.Source == "upnext"}, Count: len(items)}
	return append([]place{next}, listPlaces(lists, "podcast", v)...), nil
}

// pairPage shows a sign-in's code, and how it went.
func (a *app) pairPage(w http.ResponseWriter, r *http.Request) {
	look, done := chooseLook(w, r, view{Source: "podcast"}, "thumbnails", "zoom")
	if done {
		return
	}
	places, err := a.places(r, view{Source: "podcast"}, "Media", midnight(time.Now()))
	if err != nil {
		fail(w, err)
		return
	}
	shown := a.podcasts.pair()
	if connected := a.podcasts.connected(r.Context()); connected && shown.State == "" {
		shown.State = "connected"
	} else if !connected && shown.State == "connected" {
		shown.State = "" // It was refused since.
	}
	w.Header().Set("Cache-Control", "no-store")
	a.render(w, "connect.gohtml", map[string]any{"Look": look, "Pairing": shown, "Places": places, "Title": "Connect Pocket Casts · Today"})
}
