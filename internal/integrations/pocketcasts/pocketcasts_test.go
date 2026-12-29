package pocketcasts_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/config"
	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/integrations/pocketcasts"
	"github.com/maxexcloo/today/internal/store"
)

// captureLog has what is logged.
func captureLog(t *testing.T) *bytes.Buffer {
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return &logged
}

var sideLink = regexp.MustCompile(`<a href="([^"]*)" (?:title="[^"]*" )? ?(aria-current="page")?>(?:<span><svg aria-hidden="true"><use href="#icon-\w+" /></svg>)?([^<]*)(?:</span>)? <small(?: class="zero")?>(\d+)</small></a>`)

func TestPodcastSignIn(t *testing.T) {
	for _, test := range []struct{ pairing, state, shows string }{
		{"", "connected", "Pocket Casts Is Connected"},
		{"access_denied", "refused", "The Sign-In Was Refused"},
		{"expired_token", "expired", "The Code Expired"},
		{"invalid_client", "failed", "Pocket Casts Didn"},
	} {
		t.Run(test.state, func(t *testing.T) {
			l := apptest.WithPodcasts(t)
			logged := captureLog(t)
			l.Do(`DELETE FROM settings WHERE name = '` + apptest.PodcastToken + `'`)
			l.App.PocketCasts.Least = 20 * time.Millisecond
			l.Casts.Pairing = "authorization_pending"
			if page := l.Page("/podcasts"); !strings.Contains(page, `action="/podcasts/connect"`) || strings.Contains(page, "Connect YouTube") {
				t.Errorf("got %s", page)
			}
			if code := l.Post("/podcasts/connect", nil); code != http.StatusSeeOther {
				t.Fatalf("got %d", code)
			}
			page := l.Page("/podcasts/connect")
			for _, want := range []string{"ABCD-1234", `href="https://pocketcasts.com/pair"`, "data-waiting", "data-copy hidden"} {
				if !strings.Contains(page, want) {
					t.Errorf("no %s in %s", want, page)
				}
			}
			if strings.Contains(page, "secret-device") {
				t.Error("the page has the device's code")
			}
			l.Post("/podcasts/connect", nil) // Pressing it again keeps the code already shown.
			l.Casts.Lock()
			if n := strings.Count(strings.Join(l.Casts.Asked, " "), "/device/authorize"); n != 1 {
				t.Errorf("asked for %d codes", n)
			}
			l.Casts.Pairing = test.pairing
			l.Casts.Unlock()
			for range 200 {
				if l.App.PocketCasts.Pairing().State != "waiting" {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			if page := l.Page("/podcasts/connect"); l.App.PocketCasts.Pairing().State != test.state || !strings.Contains(page, test.shows) || strings.Contains(page, "ABCD") || strings.Contains(page, "data-waiting") || strings.Contains(page, "Try Again") != (test.state != "connected") {
				t.Errorf("got %q and %s", l.App.PocketCasts.Pairing().State, page)
			}
			if want := map[bool]string{true: "refresh-1"}[test.state == "connected"]; l.Token() != want {
				t.Errorf("kept %q", l.Token())
			}
			for _, secret := range []string{"secret-device", "ABCD", "refresh-", "access-", "reader@"} {
				if strings.Contains(logged.String(), secret) {
					t.Errorf("logged %s", logged)
				}
			}
		})
	}
}

func TestPodcastSignInEndsWithItsCode(t *testing.T) {
	l := apptest.WithPodcasts(t)
	l.Do(`DELETE FROM settings WHERE name = '` + apptest.PodcastToken + `'`)
	l.App.PocketCasts.Least = 10 * time.Millisecond
	l.Casts.Pairing = "authorization_pending"
	l.Casts.Say("/device/authorize", `{"device_code":"d","user_code":"C","verification_uri":"https://pocketcasts.com/pair","expires_in":"1"}`, 0)
	l.Post("/podcasts/connect", nil)
	time.Sleep(1200 * time.Millisecond)
	if page := l.Page("/podcasts/connect"); !strings.Contains(page, "The Code Expired") {
		t.Errorf("got %s", page)
	}
}

func TestPodcastSignInOnlyLinksToPocketCasts(t *testing.T) {
	l := apptest.WithPodcasts(t)
	l.Do(`DELETE FROM settings WHERE name = '` + apptest.PodcastToken + `'`)
	for _, link := range []string{"", "http://pocketcasts.com/pair", "https://pocketcasts.com.example/pair", "https://pocketcasts.com@example.com/pair", "https://example.com/pocketcasts.com", "javascript:alert(1)"} {
		l.Casts.Say("/device/authorize", `{"device_code":"d","user_code":"C","verification_uri":"`+link+`"}`, 0)
		l.Post("/podcasts/connect", nil)
		page := l.Page("/podcasts/connect")
		if !strings.Contains(page, "Pocket Casts Didn") || link != "" && strings.Contains(page, link) {
			t.Errorf("%s: got %s", link, page)
		}
	}
	for _, answer := range []string{`{}`, `[]`, `not JSON`, `{"device_code":7}`} {
		l.Casts.Say("/device/authorize", answer, 0)
		l.Post("/podcasts/connect", nil)
		if state := l.App.PocketCasts.Pairing().State; state != "failed" {
			t.Errorf("%s: got %q", answer, state)
		}
	}
}

func TestPodcastTokenIsReplaced(t *testing.T) {
	l := apptest.WithPodcasts(t)
	l.Again(false)
	if l.Token() != "refresh-1" {
		t.Errorf("kept %q", l.Token())
	}
	// An access token refused early is replaced, and what was asked is asked again.
	l.Casts.Access = 50
	l.Again(false)
	if l.Token() != "refresh-2" {
		t.Errorf("kept %q", l.Token())
	}

	// The reader needn't connect again when it only can't be reached.
	l.App.PocketCasts.DropAccess()
	for _, code := range []int{http.StatusBadGateway, http.StatusOK} {
		l.Casts.Say("/user/token", "{}", code)
		l.Again(true)
	}
	real := l.App.PocketCasts.API
	l.App.PocketCasts.API = "http://127.0.0.1:1"
	l.Again(true)
	l.App.PocketCasts.API = real
	if l.Token() != "refresh-2" || strings.Contains(l.Page("/podcasts"), "Connect Pocket Casts") {
		t.Errorf("kept %q", l.Token())
	}

	// But must when it is refused, which leaves everything here.
	l.Casts.Say("/user/token", `{"error":"invalid_grant"}`, http.StatusBadRequest)
	if err := l.App.PocketCasts.Sync(t.Context()); !errors.Is(err, pocketcasts.ErrConnect) {
		t.Errorf("got %v", err)
	}
	if page := l.Page("/podcasts"); l.Token() != "" || !strings.Contains(page, "Connect Pocket Casts") || !strings.Contains(page, "Episode 1") {
		t.Errorf("kept %q and got %s", l.Token(), page)
	}
}

func TestPodcastsSlowDown(t *testing.T) {
	l := apptest.WithPodcasts(t)
	l.Casts.Say("/user/new_releases", "", http.StatusTooManyRequests)
	l.Again(true)
	asked := len(l.Casts.Asked)
	l.Again(true)
	if len(l.Casts.Asked) != asked {
		t.Errorf("asked for %q", l.Casts.Asked[asked:])
	}
	p := l.App.PocketCasts
	for _, test := range []struct {
		after string
		want  time.Duration
	}{{"", 2 * time.Minute}, {"600", 10 * time.Minute}, {"soon", 8 * time.Minute}, {"99999999999", 24 * time.Hour}} {
		p.SlowDown(test.after)
		_, resume := p.Slowed()
		if left := time.Until(resume); left > test.want || left < test.want-time.Second {
			t.Errorf("%q: waits %s, want %s", test.after, left, test.want)
		}
	}
	for range 10 {
		p.SlowDown("")
	}
	if pause, _ := p.Slowed(); pause != pocketcasts.LongestPause {
		t.Errorf("waits %s", pause)
	}
}

func TestNewEpisodes(t *testing.T) {
	l := apptest.WithPodcasts(t)
	l.Again(false)
	l.Changed()
	i := l.Item(3)
	if i.Source != "podcast" || i.ExternalID != apptest.UUID(1) || i.URL != store.EpisodeURL+apptest.UUID(1) || i.Section != "A Show" || i.Show != apptest.UUID(100) || i.Length != 3720 {
		t.Errorf("got %+v", i)
	}
	page := l.Page("/podcasts")
	for _, want := range []string{"<title>Pocket Casts · Today</title>", `<body class="episodes `, "1 Hr 2 Min", "Episode 1", "Episode 2", `src="https://static.pocketcasts.com/discover/images/webp/480/` + apptest.UUID(100) + `.webp"`, `title="Played"`, `title="Queue"`, `title="Star"`} {
		if !strings.Contains(page, want) {
			t.Errorf("no %s in %s", want, page)
		}
	}
	for _, not := range []string{"Connect", "Watched", "Add Playlist", "i.ytimg.com"} {
		if strings.Contains(page, not) {
			t.Errorf("%s in %s", not, page)
		}
	}
	if page := l.Page("/youtube"); strings.Contains(page, "Episode 1") || !strings.Contains(page, "A video") {
		t.Errorf("got %s", page)
	}

	// Later answers add nothing twice, and one missing something takes nothing away.
	l.Casts.Set(1, "title", "Episode 1, Again")
	l.Casts.Set(1, "duration", nil)
	delete(l.Casts.Episodes[apptest.UUID(1)], "podcastTitle")
	l.Again(false)
	if i := l.Item(3); i.Title != "Episode 1, Again" || i.Length != 3720 || i.Section != "A Show" || l.Count(`SELECT COUNT(*) FROM items WHERE source = 'podcast'`) != 2 {
		t.Errorf("got %+v", i)
	}
}

func TestEpisodesWithWrongFields(t *testing.T) {
	l := apptest.WithPodcasts(t)
	good := fmt.Sprintf(`{"uuid":"%s","title":"Good","podcastUuid":"%s","podcastTitle":"A Show","published":"2026-01-02T03:04:05Z","duration":"90","playingStatus":"3"}`, apptest.UUID(7), apptest.UUID(100))
	l.Casts.Say("/user/new_releases", `{"total":"many","episodes":[null,7,"text",{},{"uuid":"../../elsewhere"},{"uuid":"`+apptest.UUID(8)+`","title":["wrong"]},{"uuid":"`+apptest.UUID(9)+`"},
		{"uuid":"`+apptest.UUID(6)+`","title":"A file","podcastUuid":"`+pocketcasts.UserFiles+`"},`+good+`]}`, 0)
	l.Again(false)
	items, err := l.Items(t.Context(), "source = 'podcast'")
	if err != nil || len(items) != 1 || items[0].Title != "Good" || items[0].Length != 90 || items[0].Watch != "watched" {
		t.Errorf("got %+v, %v", items, err)
	}
	for _, answer := range []string{`{}`, `[]`, `null`, `{"episodes":null}`, `{"episodes":{}}`, `<html>`, ``} {
		for _, path := range []string{"/user/new_releases", "/user/in_progress", "/up_next/list", "/user/starred", "/user/history"} {
			if answer == `{"episodes":{}}` && path == "/up_next/list" {
				continue // Up Next is empty.
			}
			l.Casts.Lock()
			l.Casts.Answers = map[string]string{path: answer}
			l.Casts.Unlock()
			l.Again(true)
		}
	}
	if l.Count(`SELECT COUNT(*) FROM items WHERE source = 'podcast' AND title = 'Good'`) != 1 {
		t.Error("lost an episode")
	}
}

func TestOnePartFailingLeavesTheRest(t *testing.T) {
	l := apptest.WithPodcasts(t)
	l.Casts.UpNext = []string{apptest.UUID(3)}
	l.Casts.Say("/user/new_releases", "", http.StatusInternalServerError)
	l.Casts.Say("/user/playlist/list", "", http.StatusBadGateway)
	l.Again(true)
	if got := upNext(l); got != "3" {
		t.Errorf("got %q", got)
	}
	if page := l.Page("/hn"); !strings.Contains(page, "A story") {
		t.Errorf("got %s", page)
	}
}

func TestUpNextOnlyTakesInAtFirst(t *testing.T) {
	l := apptest.WithPodcasts(t)
	l.Casts.UpNext = []string{apptest.UUID(3), apptest.UUID(1)}
	l.Casts.Starred = []string{apptest.UUID(2)}
	l.Casts.Set(2, "starred", true)
	l.Casts.Set(2, "playingStatus", pocketcasts.StatusInProgress)
	l.Casts.Set(4, "playingStatus", pocketcasts.StatusPlayed)
	l.Casts.Fresh = append(l.Casts.Fresh, apptest.UUID(4))
	l.Again(false)
	l.Changed()
	l.IsWatch(3, "later")
	l.IsWatch(4, "") // One in progress is neither.
	l.IsWatch(5, "watched")
	starred(l, 4, true)
	l.Rated(4, 0)
	if got := upNext(l); got != "13" {
		t.Errorf("got %q", got)
	}
}

func TestUpNextShapes(t *testing.T) {
	row := func(n int, withID bool) string {
		id := ""
		if withID {
			id = `"uuid":"` + apptest.UUID(n) + `",`
		}
		return fmt.Sprintf(`{%s"title":"Episode %d","podcast":"%s","url":"https://audio.example/%d.mp3","published":"2026-01-02T03:04:05Z"}`, id, n, apptest.UUID(100), n)
	}
	for name, answer := range map[string]string{
		"by ID with an order":    `{"serverModified":"5","order":["` + apptest.UUID(1) + `","` + apptest.UUID(3) + `"],"episodes":{"` + apptest.UUID(1) + `":` + row(1, false) + `,"` + apptest.UUID(3) + `":` + row(3, false) + `}}`,
		"by ID without an order": `{"serverModified":5,"episodes":{"` + apptest.UUID(1) + `":` + row(1, false) + `,"` + apptest.UUID(3) + `":` + row(3, false) + `}}`,
		"a list":                 `{"serverModified":5,"episodes":[` + row(1, true) + `,` + row(3, true) + `]}`,
	} {
		t.Run(name, func(t *testing.T) {
			l := apptest.WithPodcasts(t)
			l.Casts.Say("/up_next/list", answer, 0)
			l.Again(false)
			if got := upNext(l); len(got) != 2 || !strings.Contains(got, "1") || !strings.Contains(got, "3") {
				t.Errorf("got %q", got)
			}
		})
	}
}

func TestUpNextKeepsWhatAPartialAnswerLeavesOut(t *testing.T) {
	l := apptest.WithPodcasts(t)
	l.Casts.UpNext = []string{apptest.UUID(1), apptest.UUID(2)}
	l.Again(false)
	l.IsWatch(3, "later")
	for _, answer := range []string{
		`{"episodes":{},"order":[],"serverModified":2000}`,
		`{"episodes":[],"serverModified":2000}`,
		`{"episodes":{"` + apptest.UUID(2) + `":{"title":"Episode 2"}},"order":["` + apptest.UUID(1) + `","` + apptest.UUID(2) + `"],"serverModified":2000}`,
		`{"episodes":[{"uuid":"` + apptest.UUID(2) + `"},7],"serverModified":2000}`,
		`{"episodes":[{"uuid":"` + apptest.UUID(2) + `"}]}`,
		`{"episodes":[{"uuid":"` + apptest.UUID(2) + `"}],"serverModified":1000}`,
	} {
		l.Casts.Say("/up_next/list", answer, 0)
		l.Again(false)
		l.IsWatch(3, "later")
		l.IsWatch(4, "later")
	}
	l.Casts.Say("/up_next/list", "", 0)
	l.Casts.Changes = []string{"something elsewhere"}
	l.Casts.UpNext = []string{apptest.UUID(2)}
	l.Again(false)
	l.IsWatch(3, "")
	l.IsWatch(4, "later")

	// One played there leaves Queue, even when that empties Up Next.
	l.Casts.UpNext = nil
	l.Casts.Set(2, "playingStatus", pocketcasts.StatusPlayed)
	l.Again(false)
	l.IsWatch(4, "watched")
}

func TestQueueingAnEpisode(t *testing.T) {
	l := apptest.WithPodcasts(t)
	l.Again(false)
	l.Casts.Set(1, "playedUpTo", 77)
	l.Casts.Set(1, "playingStatus", pocketcasts.StatusInProgress)
	published := l.Casts.Episodes[apptest.UUID(1)]["published"]
	l.Watch("3", "later")
	l.Send(false)
	l.Changed(fmt.Sprintf(`/up_next/play_last {"episode":{"podcast":"%s","published":"%s","title":"Episode 1","url":"https://audio.example/1.mp3","uuid":"%s"},"version":2}`, apptest.UUID(100), published, apptest.UUID(1)))
	l.Send(false)
	l.Changed() // It is sent once.
	if len(l.YouTube.Changes) != 0 || upNext(l) != "1" {
		t.Errorf("asked YouTube for %v", l.YouTube.Changes)
	}

	// Playing it keeps the position, and takes it out of Up Next.
	l.Watch("3", "watched")
	l.Send(false)
	l.Changed(
		fmt.Sprintf(`/sync/update_episode {"duration":3720,"podcast":"%s","position":77,"status":3,"uuid":"%s"}`, apptest.UUID(100), apptest.UUID(1)),
		fmt.Sprintf(`/up_next/remove {"uuids":["%s"],"version":2}`, apptest.UUID(1)))
	l.Casts.Set(1, "playingStatus", pocketcasts.StatusPlayed)
	l.Watch("3", "")
	l.Send(false)
	l.Changed(fmt.Sprintf(`/sync/update_episode {"duration":3720,"podcast":"%s","position":77,"status":2,"uuid":"%s"}`, apptest.UUID(100), apptest.UUID(1)))
}

func TestEpisodeAlreadyInUpNextIsNotAddedAgain(t *testing.T) {
	l := apptest.WithPodcasts(t)
	l.Again(false)
	l.Casts.UpNext = []string{apptest.UUID(1), apptest.UUID(2)} // It was added there since, and adding it again would move it.
	l.Watch("3", "later")
	l.Send(false)
	l.Changed()
	l.IsWatch(3, "later")
}

func TestQueueWaitsUntilUpNextIsKnown(t *testing.T) {
	l := apptest.WithPodcasts(t)
	l.Again(false)
	l.Casts.Say("/up_next/list", "", http.StatusBadGateway)
	l.Watch("3", "later")
	l.Send(true)
	l.Changed()
	l.Casts.Say("/up_next/list", "", 0)
	l.Casts.Say("/user/episode", `{"uuid":"`+apptest.UUID(1)+`"}`, 0)
	l.Watch("4", "watched") // Its position isn't in the answer, so sending could lose it.
	l.Send(true)
	if l.Count(`SELECT COUNT(*) FROM unsent WHERE kind = 'played' AND item_id = 4`) != 1 {
		t.Error("didn't keep the press")
	}
	l.IsWatch(4, "watched")
}

func TestRefusedEpisodeIsNotSentAgain(t *testing.T) {
	l := apptest.WithPodcasts(t)
	l.Again(false)
	l.Casts.Say("/up_next/play_last", "", http.StatusBadRequest)
	l.Watch("3", "later")
	l.Watch("2", "later")
	l.Send(false)
	asked := len(l.Casts.Asked)
	l.Send(false)
	if len(l.Casts.Asked) != asked {
		t.Errorf("asked for %q", l.Casts.Asked[asked:])
	}
	const line = "Pocket Casts refused to add to Up Next: Episode 1<"
	for path, want := range map[string]bool{"/queue": true, "/queue/podcast": true, "/queue/unplayed": true, "/queue/youtube": false, "/queue/playlist": false} {
		if page := l.Page(path); strings.Contains(page, line) != want {
			t.Errorf("%s: got %s", path, page)
		}
	}
}

func TestPlayedAndStarredBothWays(t *testing.T) {
	l := apptest.WithPodcasts(t)
	l.Again(false)
	l.Casts.Played = []string{apptest.UUID(1), apptest.UUID(2)}
	l.Casts.Set(1, "playingStatus", pocketcasts.StatusPlayed)
	l.Casts.Set(2, "playingStatus", pocketcasts.StatusInProgress)
	l.Casts.Starred = []string{apptest.UUID(1)}
	l.Casts.Set(1, "starred", true)
	l.Again(false)
	l.Changed()
	l.IsWatch(3, "watched")
	l.IsWatch(4, "")
	starred(l, 3, true)

	// An empty list of stars says nothing, but the episode itself does.
	l.Casts.Starred = nil
	l.Casts.Set(1, "playingStatus", pocketcasts.StatusUnplayed)
	l.Casts.Say("/user/episode", "", http.StatusInternalServerError)
	l.Casts.Played, l.Casts.Fresh = nil, []string{apptest.UUID(2)}
	l.Again(true)
	starred(l, 3, true)
	l.IsWatch(3, "watched")
	l.Casts.Say("/user/episode", "", 0)
	l.Casts.Set(1, "starred", false)
	l.Do(`UPDATE episodes SET asked = 0`)
	l.Again(false)
	starred(l, 3, false)
	l.IsWatch(3, "")

	// A press here wins until Pocket Casts has had time to say so too.
	l.Presses("/item/4/save", url.Values{"value": {"1"}})
	l.Again(false)
	l.Changed(star(2, true))
	l.Again(false)
	starred(l, 4, true)
	l.Presses("/item/4/save", url.Values{"value": {"0"}})
	l.Send(false)
	l.Changed(star(2, false))
	starred(l, 4, false)
	l.Send(false)
	l.Changed() // It is sent once.
}

// star is what is sent to star an episode, or to take its star off.
func star(n int, on bool) string {
	return fmt.Sprintf(`/sync/update_episode_star {"podcast":"%s","star":%t,"uuid":"%s"}`, apptest.UUID(100), on, apptest.UUID(n))
}

// starred checks whether an episode is saved, and that its button says so.
func starred(l apptest.Podcasts, id int64, want bool) {
	l.Helper()
	if got := l.Item(id).Bookmarked != 0; got != want {
		l.Errorf("item %d is saved: %v, want %v", id, got, want)
	}
	_, form, _ := strings.Cut(l.Page("/podcasts"), fmt.Sprintf(`action="/item/%d/save"`, id))
	if form, _, _ = strings.Cut(form, "</form>"); !strings.Contains(form, fmt.Sprintf(`aria-pressed="%t" title="Star"`, want)) || !strings.Contains(form, "#icon-star") {
		l.Errorf("item %d has %s, want %v", id, form, want)
	}
}

func TestLikesOfEpisodesStayHere(t *testing.T) {
	l := apptest.WithPodcasts(t)
	l.Casts.Starred = []string{apptest.UUID(1)}
	l.Casts.Set(1, "starred", true)
	l.Again(false)
	for _, value := range []string{"1", "-1", "0"} {
		for _, id := range []string{"3", "4"} {
			l.Presses("/item/"+id+"/rating", url.Values{"value": {value}})
		}
		l.Again(false)
		l.Changed()
		l.Rated(3, map[string]int{"-1": -1, "0": 0, "1": 1}[value])
		starred(l, 3, true)
		starred(l, 4, false)
	}
}

func TestPodcastPlaylists(t *testing.T) {
	l := apptest.WithPodcasts(t)
	in := func(ns ...int) (rows []integration.Object) {
		for _, n := range ns {
			rows = append(rows, integration.Object{"episode": apptest.UUID(n), "podcast": apptest.UUID(100), "title": fmt.Sprintf("Episode %d", n), "published": l.Casts.Episodes[apptest.UUID(n)]["published"]})
		}
		return rows
	}
	mine := integration.Object{"uuid": apptest.UUID(200), "title": "Mine", "manual": true, "episodes": in(1, 3), "episodeOrder": []string{apptest.UUID(3), apptest.UUID(1)}, "sortType": 9}
	l.Casts.Playlists = []integration.Object{mine,
		{"uuid": apptest.UUID(201), "title": "Smart", "manual": false, "allPodcasts": true, "unplayed": true},
		{"uuid": apptest.UUID(202), "title": "Unmarked"},
		{"uuid": apptest.UUID(203), "title": "Gone", "manual": true, "isDeleted": true}}
	l.Casts.UpNext = []string{apptest.UUID(1), apptest.UUID(2)}
	l.Again(false)
	l.Changed()
	path := l.List("Mine").Address()
	names := func(page string) string {
		var names []string
		for _, line := range strings.Split(page, "<article")[1:] {
			_, after, _ := strings.Cut(line, `title="Episode `)
			names = append(names, after[:1])
		}
		return strings.Join(names, "")
	}
	page := l.Page(path)
	if names(page) != "31" || !strings.Contains(page, "Read Only") {
		t.Errorf("got %s", page)
	}
	for _, not := range []string{"Add Playlist", "Rename", "Delete", `aria-label="Move To"`, "Unmarked", "Gone", "Connect"} {
		if strings.Contains(page, not) {
			t.Errorf("%s in %s", not, page)
		}
	}
	for sort, want := range map[int]string{pocketcasts.SortNewest: "13", pocketcasts.SortOldest: "31"} {
		mine["sortType"] = sort
		l.Again(false)
		if got := names(l.Page(path)); got != want {
			t.Errorf("sorted by %d: got %s, want %s", sort, got, want)
		}
	}

	// Everything has both services' items once each, and each service's page only its own.
	l.Watch("2", "later")
	for path, want := range map[string][]string{"/queue": {"A video", "Episode 1", "Episode 2", "Episode 3"}, "/queue/podcast": {"Episode 1", "Episode 2", "Episode 3"}, "/queue/youtube": {"A video"}} {
		page := l.Page(path)
		if strings.Count(page, "<article") != len(want) {
			t.Errorf("%s: got %s", path, page)
		}
		for _, title := range want {
			if !strings.Contains(page, `title="`+title+`"`) {
				t.Errorf("%s: no %s", path, title)
			}
		}
	}
	if got := upNext(l); got != "12" {
		t.Errorf("got %q in Up Next", got)
	}
	var places []string
	for _, link := range sideLink.FindAllStringSubmatch(apptest.Sidebar.FindString(l.Page("/queue")), -1) {
		places = append(places, link[3]+" "+link[4])
	}
	if want := []string{"All 4", "Pocket Casts 3", "Mine 2", "Smart 3", "Stremio 0", "YouTube 1"}; !slices.Equal(places, want) {
		t.Errorf("got %q", places)
	}

	// Nothing wrong or missing empties a playlist, but emptying it there does.
	for _, answer := range []string{`{}`, `{"playlists":null}`, `{"playlists":[]}`, `[]`, `{"playlists":[{"title":"Mine","manual":true}]}`,
		`{"playlists":[{"uuid":"` + apptest.UUID(200) + `","title":"Mine","manual":true}]}`,
		`{"playlists":[{"uuid":"` + apptest.UUID(200) + `","title":"Mine","manual":true,"episodes":[]}]}`,
		`{"playlists":[{"uuid":"` + apptest.UUID(200) + `","title":"Mine","manual":true,"episodes":[{"episode":"` + apptest.UUID(1) + `"}],"episodeOrder":["` + apptest.UUID(1) + `","` + apptest.UUID(3) + `"]}]}`} {
		l.Casts.Say("/user/playlist/list", answer, 0)
		l.App.PocketCasts.Reset()
		l.App.PocketCasts.Sync(t.Context())
		if got := len(names(l.Page(path))); got != 2 {
			t.Errorf("%s: left %d", answer, got)
		}
	}
	l.Casts.Say("/user/playlist/list", "", 0)
	mine["episodes"], mine["episodeOrder"] = []integration.Object{}, []string{}
	l.Again(false)
	if page := l.Page(path); !strings.Contains(page, "This Playlist Is Empty") {
		t.Errorf("got %s", page)
	}
	l.Casts.Playlists = l.Casts.Playlists[2:]
	l.Again(false)
	if l.Count(`SELECT COUNT(*) FROM lists WHERE service = 'podcast'`) != 0 {
		t.Error("kept a deleted playlist")
	}
}

// smartPlaylist gives the episodes of the playlist called Smart, by their numbers and in order.
func smartPlaylist(l apptest.Podcasts) (numbers string) {
	l.Helper()
	for _, title := range episodeTitle.FindAllStringSubmatch(l.Page(l.List("Smart").Address()), -1) {
		numbers += title[1]
	}
	return numbers
}

func TestSmartPodcastPlaylists(t *testing.T) {
	l := apptest.WithPodcasts(t)
	for n := 5; n <= 6; n++ {
		l.Casts.Episodes[apptest.UUID(n)] = maps.Clone(l.Casts.Episodes[apptest.UUID(1)])
		l.Casts.Set(n, "uuid", apptest.UUID(n))
		l.Casts.Set(n, "title", fmt.Sprintf("Episode %d", n))
	}
	// 1 is unplayed, 2 in progress, 3 played, 4 starred, 5 of another show and 6 archived.
	for n, minutes := range []int{10, 30, 60, 90, 45, 20} {
		l.Casts.Set(n+1, "duration", minutes*60)
		l.Casts.Set(n+1, "published", time.Now().Add(-time.Duration(n*20+1)*time.Hour).UTC().Format(time.RFC3339))
		l.Casts.Fresh = append(l.Casts.Fresh[:n:n], apptest.UUID(n+1))
	}
	start(l, 2)
	l.Casts.Set(3, "playingStatus", pocketcasts.StatusPlayed)
	l.Casts.Set(4, "starred", true)
	l.Casts.Starred = []string{apptest.UUID(4)}
	l.Casts.Set(5, "podcastUuid", apptest.UUID(101))
	l.Casts.Set(5, "podcastTitle", "Another Show")
	l.Casts.Set(6, "isDeleted", true)
	l.Again(false)

	one, other := apptest.UUID(100), strings.ToUpper(apptest.UUID(101))
	for _, each := range []struct{ rules, want string }{
		{`"allPodcasts":true`, "12345"},
		{`"allPodcasts":true,"podcastUuids":"` + other + `"`, "12345"},
		{`"allPodcasts":false,"podcastUuids":"` + other + `"`, "5"},
		{`"podcastUuids":"` + one + `, ` + other + `"`, "12345"},
		{`"podcasts":"` + one + `"`, "1234"},
		{`"podcasts":["` + one + `","` + other + `"]`, "12345"},
		{`"podcasts":"[\"` + other + `\"]"`, "5"},
		{`"allPodcasts":false,"podcastUuids":"","unplayed":true`, ""},
		{`"allPodcasts":true,"unplayed":true`, "145"},
		{`"allPodcasts":true,"partiallyPlayed":true`, "2"},
		{`"allPodcasts":true,"inProgress":true`, "2"},
		{`"allPodcasts":true,"finished":true`, "3"},
		{`"allPodcasts":true,"completed":true`, "3"},
		{`"allPodcasts":true,"unplayed":true,"partiallyPlayed":true`, "1245"},
		{`"allPodcasts":true,"unplayed":true,"partiallyPlayed":true,"finished":true`, "12345"},
		{`"allPodcasts":true,"starred":true`, "4"},
		{`"allPodcasts":true,"filterHours":24`, "12"},
		{`"allPodcasts":true,"filterHours":0`, "12345"},
		{`"allPodcasts":true,"filterHours":9000000000000000`, "12345"},
		{`"allPodcasts":true,"filterDuration":true,"longerThan":30,"shorterThan":60`, "235"},
		{`"allPodcasts":true,"filterDuration":true,"longerThan":60`, "34"},
		{`"allPodcasts":true,"filterDuration":false,"longerThan":60`, "12345"},
		{`"allPodcasts":true,"sortType":0`, "12345"},
		{`"allPodcasts":true,"sortType":1`, "54321"},
		{`"allPodcasts":true,"sortType":2`, "12534"},
		{`"allPodcasts":true,"sortType":"3"`, "43521"},
		{`"allPodcasts":true,"sortType":9`, "12345"},
		{`"podcastUuids":"` + one + `","unplayed":true,"filterHours":72,"filterDuration":true,"longerThan":60,"starred":true`, "4"},
		// Those that Pocket Casts gives are believed over the rules.
		{`"allPodcasts":true,"starred":true,"episodes":[{"episode":"` + apptest.UUID(1) + `"},{"episode":"` + apptest.UUID(2) + `"}],"sortType":1`, "21"},
	} {
		l.Casts.Say("/user/playlist/list", `{"playlists":[{"uuid":"`+apptest.UUID(200)+`","title":"Smart","manual":false,`+each.rules+`}]}`, 0)
		l.Again(false)
		if got := smartPlaylist(l); got != each.want {
			t.Errorf("%s: got %q, want %q", each.rules, got, each.want)
		}
	}

	// Rules that are wrong or missing empty nothing, and neither do only some of the episodes.
	for _, rules := range []string{`"unplayed":true`, `"podcastUuids":null,"starred":true`, `"podcastUuids":"wrong"`, `"podcastUuids":7`, `"podcasts":["` + one + `",7]`,
		`"allPodcasts":true,"episodes":[{"episode":"wrong"}]`, `"allPodcasts":true,"episodes":[],"episodeOrder":["` + apptest.UUID(1) + `"]`} {
		l.Casts.Say("/user/playlist/list", `{"playlists":[{"uuid":"`+apptest.UUID(200)+`","title":"Smart",`+rules+`}]}`, 0)
		l.Again(true)
		if got := smartPlaylist(l); got != "21" {
			t.Errorf("%s: left %q", rules, got)
		}
	}
	l.Changed()
}

func TestPodcastPlaylistsKeptApartFromQueue(t *testing.T) {
	l := apptest.WithPodcasts(t)
	playlist := func(id int, title string, ns ...int) integration.Object {
		rows, order := []integration.Object{}, []string{}
		for _, n := range ns {
			rows = append(rows, integration.Object{"episode": apptest.UUID(n), "podcast": apptest.UUID(100), "title": fmt.Sprintf("Episode %d", n), "published": l.Casts.Episodes[apptest.UUID(n)]["published"]})
			order = append(order, apptest.UUID(n))
		}
		return integration.Object{"uuid": apptest.UUID(id), "title": title, "manual": true, "episodes": rows, "episodeOrder": order}
	}
	l.Casts.Playlists = []integration.Object{playlist(200, "MUSIC", 1, 2, 3), playlist(201, "Mine", 2)}
	l.Casts.UpNext = []string{apptest.UUID(1)}
	l.Again(false)
	l.Changed()
	expect := func(want ...string) {
		t.Helper()
		var places []string
		for _, link := range sideLink.FindAllStringSubmatch(apptest.Sidebar.FindString(l.Page("/queue/podcast")), -1) {
			places = append(places, link[3]+" "+link[4])
		}
		if !slices.Equal(places, want) {
			t.Errorf("got %q, want %q", places, want)
		}
	}
	// Episode 1 is in Up Next too, and 2 in another playlist and new.
	expect("All 2", "Pocket Casts 2", "Mine 1", "MUSIC 3", "Stremio 0", "YouTube 0")
	for path, shown := range map[string]bool{"/queue": false, "/queue/podcast": false, l.List("MUSIC").Address(): true} {
		page := l.Page(path)
		if !strings.Contains(page, `title="Episode 1"`) || !strings.Contains(page, `title="Episode 2"`) || strings.Contains(page, `title="Episode 3"`) != shown {
			t.Errorf("%s: got %s", path, page)
		}
	}
}

func TestPodcastPlaylistsAreNotChanged(t *testing.T) {
	l := apptest.WithPodcasts(t)
	l.Casts.Playlists = []integration.Object{{"uuid": apptest.UUID(200), "title": "Mine", "manual": true, "episodes": []integration.Object{{"episode": apptest.UUID(1), "podcast": apptest.UUID(100), "title": "Episode 1"}}, "episodeOrder": []string{apptest.UUID(1)}}}
	l.Again(false)
	id := apptest.Itoa(l.List("Mine").ID)
	for path, form := range map[string]url.Values{
		"/item/4/lists":            {"add": {id}},
		"/item/3/lists":            {"remove": {id}},
		"/lists/" + id + "/delete": {},
		"/lists/" + id + "/rename": {"title": {"Other"}},
		"/lists":                   {"service": {"podcast"}, "title": {"Other"}},
		"/item/3/move?from=" + id:  {"from": {id}, "to": {"0"}},
	} {
		if code := l.Post(path, form); code < 400 {
			t.Errorf("%s: got %d", path, code)
		}
	}
	l.Send(false)
	l.Changed()
	if list := l.List("Mine"); list.Count != 1 {
		t.Errorf("got %+v", list)
	}
}

func TestPodcastsNotConnected(t *testing.T) {
	l := apptest.WithPodcasts(t)
	l.Do(`DELETE FROM settings WHERE name = '` + apptest.PodcastToken + `'`)
	for _, path := range []string{"/podcasts", "/queue/podcast", "/queue/in-progress", "/queue/unplayed"} {
		if page := l.Page(path); !strings.Contains(page, "Connect Pocket Casts") || strings.Contains(page, "Connect YouTube") {
			t.Errorf("%s: got %s", path, page)
		}
	}
	if page := l.Page("/youtube"); strings.Contains(page, "Connect") {
		t.Errorf("got %s", page)
	}
	if len(l.Casts.Asked) != 0 {
		t.Errorf("asked for %q", l.Casts.Asked)
	}
}

func TestSavingAnEpisodeStarsIt(t *testing.T) {
	l := apptest.WithPodcasts(t)
	l.Again(false)
	l.Presses("/item/3/save", url.Values{"value": {"1"}})
	l.SyncAll(false)
	l.Send(false)
	l.Changed(star(1, true))
	if len(l.Karakeep.Bookmarks) != 0 || l.Count(`SELECT COUNT(*) FROM unsent`) != 0 {
		t.Errorf("Karakeep has %v", l.Karakeep.Bookmarks)
	}
	l.Rated(3, 1)
	if page := l.Page("/saved"); !strings.Contains(page, "Episode 1") || !strings.Contains(page, "Star<") {
		t.Errorf("got %s", page)
	}
	if got := l.Find("episode 1", "saved"); len(got) != 1 {
		t.Errorf("found %q", got)
	}
	l.Presses("/item/3/save", url.Values{"value": {"0"}})
	l.SyncAll(false)
	l.Send(false)
	l.Changed(star(1, false))
	l.Rated(3, 1)
	if page := l.Page("/saved"); strings.Contains(page, "Episode 1") {
		t.Errorf("got %s", page)
	}
}

func TestEpisodesAreStarredWithoutKarakeep(t *testing.T) {
	l := apptest.WithPodcasts(t)
	l.Again(false)
	api := l.App.PocketCasts.API
	l.Config.Karakeep = config.Service{}
	l.Build()
	l.App.PocketCasts.API = api
	starred(l, 3, false)
	l.Presses("/item/3/save", url.Values{"value": {"1"}})
	l.Send(false)
	l.Changed(star(1, true))
	starred(l, 3, true)
	l.Presses("/item/3/save", url.Values{"value": {"0"}})
	l.Send(false)
	l.Changed(star(1, false))
	starred(l, 3, false)

	// Anything else has nowhere to go.
	if code := l.Post("/item/1/save", url.Values{"value": {"1"}}); code != http.StatusNotFound || l.Item(1).Bookmarked != 0 {
		t.Errorf("got %d", code)
	}
	if strings.Contains(l.Page("/hn"), "/item/1/save") {
		t.Error("a story has Save")
	}
}

func TestStarsFromBeforeTheyMeantSaved(t *testing.T) {
	l := apptest.WithPodcasts(t)
	l.Casts.Starred = []string{apptest.UUID(1), apptest.UUID(2)}
	l.Casts.Set(1, "starred", true)
	l.Casts.Set(2, "starred", true)
	l.Again(false)
	// Saving used to like instead, and the second was taken off here with its star left on.
	l.Do(`DELETE FROM bookmarks WHERE item_id = 3`)
	l.Do(`UPDATE bookmarks SET wanted = 0 WHERE item_id = 4`)
	l.Again(false)
	l.Changed()
	starred(l, 3, true)
	starred(l, 4, false)
	if i := l.Item(3); i.Bookmarked != i.At.UnixMilli() {
		t.Errorf("saved at %d", i.Bookmarked)
	}
}

func TestEpisodesInKarakeepFromBefore(t *testing.T) {
	old := func(t *testing.T) apptest.Podcasts {
		l := apptest.WithPodcasts(t)
		l.Casts.Starred = []string{apptest.UUID(1)}
		l.Casts.Set(1, "starred", true)
		l.Again(false)
		l.Karakeep.Bookmarks["old"] = store.EpisodeURL + apptest.UUID(1)
		l.Do(`UPDATE bookmarks SET bookmark_id = 'old', created = 1 WHERE item_id = 3`)
		l.SyncAll(false)
		return l
	}
	unstar := func(l apptest.Podcasts) {
		l.Helper()
		l.Presses("/item/3/save", url.Values{"value": {"0"}})
		l.SyncAll(false)
		l.Send(false)
		l.Changed(star(1, false))
		starred(l, 3, false)
	}
	t.Run("taken off", func(t *testing.T) {
		l := old(t)
		unstar(l)
		l.Holds("old", false)
	})
	t.Run("in a list", func(t *testing.T) {
		l := old(t)
		l.Karakeep.Lists["mine"] = []string{"old"}
		l.SyncAll(false)
		unstar(l) // The list holds only the bookmark, not the star.
		l.Holds("old", true)
	})
	t.Run("deleted there", func(t *testing.T) {
		l := old(t)
		l.Karakeep.Bookmarks = map[string]string{"other": "https://example.com/other"}
		l.SyncAll(false)
		l.Send(false)
		l.Changed()
		starred(l, 3, true)
		if len(l.Karakeep.Bookmarks) != 1 {
			t.Errorf("Karakeep has %v", l.Karakeep.Bookmarks)
		}
	})
}

func TestShowsAreListed(t *testing.T) {
	l := apptest.WithPodcasts(t)
	l.Casts.Shows = []integration.Object{{"uuid": apptest.UUID(100), "title": "A Show"}, {"uuid": strings.ToUpper(apptest.UUID(101)), "title": "quiet"}, {"uuid": pocketcasts.UserFiles, "title": "Files"}}
	l.Again(false)
	quiet := "/podcasts/" + apptest.UUID(101)
	both := []string{"/podcasts/" + apptest.UUID(100) + " A Show 2", quiet + " quiet 0"}
	l.ExpectUnder("/podcasts", both...)
	page := l.Page("/podcasts/" + apptest.UUID(100))
	if !strings.Contains(page, "<title>A Show · Today</title>") || strings.Count(page, "<article") != 2 || !strings.Contains(page, `<a href="/podcasts/`+apptest.UUID(100)+`">A Show</a>`) {
		t.Errorf("got %s", page)
	}
	if page := l.Page(quiet); strings.Contains(page, "<article") || strings.Contains(page, `class="more"`) || !strings.Contains(page, "<title>quiet · Today</title>") {
		t.Errorf("got %s", page)
	}

	// Nothing wrong clears the list, nor a title.
	for _, each := range []struct {
		answer string
		code   int
	}{{`{}`, 0}, {`{"podcasts":null}`, 0}, {`{"podcasts":[]}`, 0}, {`[]`, 0}, {``, 500}, {`{"podcasts":[{"uuid":"` + apptest.UUID(101) + `","title":7},null,{"title":"No ID"}]}`, 0}} {
		l.Casts.Say("/user/podcast/list", each.answer, each.code)
		l.App.PocketCasts.Reset()
		l.App.PocketCasts.Sync(t.Context())
		l.ExpectUnder("/podcasts", both...)
	}
	l.Casts.Say("/user/podcast/list", "", 0)
	l.Casts.Shows = l.Casts.Shows[1:]
	l.Again(false)
	l.ExpectUnder("/podcasts", both[1])
	if got := apptest.Under(l.Page("/podcasts/" + apptest.UUID(100))); len(got) != 2 {
		t.Errorf("an unfollowed show's page lists %q", got)
	}
}

func TestDisconnectKeepsEverythingButTheSignIn(t *testing.T) {
	l := apptest.WithPodcasts(t)
	l.Casts.Playlists = []integration.Object{{"uuid": apptest.UUID(50), "title": "A Playlist", "manual": true, "episodes": []integration.Object{}, "episodeOrder": []string{}}}
	l.Casts.Shows = []integration.Object{{"uuid": apptest.UUID(100), "title": "A Show"}}
	l.Again(false)
	l.Watch("3", "later")
	before := l.Stored()
	p := l.App.PocketCasts
	if !p.HasAccess() {
		t.Fatal("no access token is held")
	}
	p.Note(time.Minute, errors.New("an old failure"))
	if err := p.Disconnect(t.Context()); err != nil {
		t.Fatal(err)
	}
	if now := p.Status(); now.Failed || now.LastError != "" || !now.Next.IsZero() {
		t.Errorf("got %+v", now)
	}
	if l.Token() != "" || p.HasAccess() || p.Pairing().State != "" || p.Connected(t.Context()) {
		t.Errorf("kept %q", l.Token())
	}
	if after := l.Stored(); !maps.Equal(after, before) || after["lists"] == 0 || after["follows"] == 0 || after["episodes"] == 0 {
		t.Errorf("had %v, and has %v", before, after)
	}
	l.IsWatch(3, "later")
	asked := len(l.Casts.Asked)
	if err := p.Sync(t.Context()); err == nil || errors.Is(err, pocketcasts.ErrConnect) || len(l.Casts.Asked) != asked {
		t.Errorf("got %v after asking for %q", err, l.Casts.Asked[asked:])
	}
}

// at is what is sent for how far the reader is in the first episode.
func at(position, status int) string {
	return fmt.Sprintf(`/sync/update_episode {"duration":3720,"podcast":"%s","position":%d,"status":%d,"uuid":"%s"}`, apptest.UUID(100), position, status, apptest.UUID(1))
}

func place(l apptest.Podcasts, position string, ended string) {
	l.Helper()
	l.Presses("/item/3/position", url.Values{"position": {position}, "ended": {ended}})
}

func placed(l apptest.Podcasts, want int) {
	l.Helper()
	if got := l.Item(3).Position; got != want {
		l.Errorf("at %d, want %d", got, want)
	}
}

func TestPositionBothWays(t *testing.T) {
	l := apptest.WithPodcasts(t)
	l.Casts.Set(1, "playedUpTo", 100)
	l.Again(false)
	placed(l, 100)

	// Until it is sent, no reading changes it, whether or not sending works.
	place(l, "130", "")
	place(l, "160", "")
	l.Casts.Say("/sync/update_episode", "", http.StatusBadGateway)
	l.Casts.Played = []string{apptest.UUID(1)}
	l.Do(`UPDATE episodes SET asked = 0`)
	l.Again(true)
	placed(l, 160)
	l.Changed()
	l.Casts.Say("/sync/update_episode", "", 0)
	l.Send(false)
	l.Changed(at(160, pocketcasts.StatusInProgress)) // Only the last.
	l.Send(false)
	l.Changed()

	// Pocket Casts can take a while to say so itself.
	l.Again(false)
	placed(l, 160)
	l.Settle()
	l.Casts.Set(1, "playedUpTo", nil)
	l.Again(false)
	placed(l, 160)
	l.Casts.Set(1, "playedUpTo", 900)
	l.Casts.Fresh = []string{apptest.UUID(2)} // Only what was listened to has it now.
	l.Again(false)
	placed(l, 900)

	// The same place as was last sent is news when it moved there since.
	place(l, "160", "")
	l.Send(false)
	l.Changed(at(160, pocketcasts.StatusInProgress))
	placed(l, 160)
}

func TestPlayingToTheEnd(t *testing.T) {
	l := apptest.WithPodcasts(t)
	l.Again(false)
	l.Watch("3", "later")
	l.Send(false)
	l.Casts.Lock()
	l.Casts.Changes = nil
	l.Casts.UpNext = []string{apptest.UUID(1)}
	l.Casts.Unlock()
	place(l, "3719", "1")
	l.IsWatch(3, "watched")
	l.Send(false)
	// It still says how it was, which must not bring the old position back.
	l.Changed(at(3719, pocketcasts.StatusPlayed), at(3719, pocketcasts.StatusPlayed), fmt.Sprintf(`/up_next/remove {"uuids":["%s"],"version":2}`, apptest.UUID(1)))
	l.Again(false)
	l.IsWatch(3, "watched")
	placed(l, 3719)

	// Listening again leaves it played.
	place(l, "30", "")
	l.Send(false)
	l.Changed(at(30, pocketcasts.StatusPlayed))
	l.IsWatch(3, "watched")
}

func TestPositionPastTheLengthKnown(t *testing.T) {
	l := apptest.WithPodcasts(t)
	l.Again(false)
	place(l, "3800", "")
	l.Send(false)
	l.Changed(fmt.Sprintf(`/sync/update_episode {"podcast":"%s","position":3800,"status":2,"uuid":"%s"}`, apptest.UUID(100), apptest.UUID(1)))
}

func TestRefusedPositionIsNotSentAgain(t *testing.T) {
	l := apptest.WithPodcasts(t)
	l.Again(false)
	l.Casts.Say("/sync/update_episode", "", http.StatusBadRequest)
	place(l, "50", "")
	l.Send(false)
	asked := len(l.Casts.Asked)
	l.Send(false)
	if len(l.Casts.Asked) != asked {
		t.Errorf("asked for %q", l.Casts.Asked[asked:])
	}
	placed(l, 50)
}

// upNext are the numbers of the episodes in the player's queue, the newest first.
func upNext(l apptest.Podcasts) (numbers string) {
	l.Helper()
	var episodes []struct{ Title string }
	if err := json.Unmarshal([]byte(l.Page("/player/queue")), &episodes); err != nil {
		l.Fatal(err)
	}
	for _, e := range episodes {
		numbers += strings.TrimPrefix(e.Title, "Episode ")
	}
	return numbers
}

// queued checks which episodes, by their numbers and newest first, Up Next and each of Pocket Casts' places in Queue
// have, that the sidebar counts them so, and that its own page has them all once.
func queued(l apptest.Podcasts, next, inProgress, unplayed, all string) {
	l.Helper()
	if got := upNext(l); got != next {
		l.Errorf("Up Next has %q, want %q", got, next)
	}
	counts := map[string]string{}
	for _, link := range sideLink.FindAllStringSubmatch(apptest.Sidebar.FindString(l.Page("/queue")), -1) {
		counts[link[3]] = link[4]
	}
	for _, each := range []struct{ path, label, want string }{{"/queue/in-progress", "In Progress", inProgress}, {"/queue/unplayed", "Unplayed", unplayed}, {"/queue/podcast", "Pocket Casts", all}} {
		got := ""
		for _, title := range episodeTitle.FindAllStringSubmatch(l.Page(each.path), -1) {
			got += title[1]
		}
		// Once connected, the sidebar has Pocket Casts' own playlists instead of these.
		count, listed := counts[each.label]
		if got != each.want || listed != (each.label == "Pocket Casts" || l.Token() == "") || listed && count != fmt.Sprint(len(each.want)) {
			l.Errorf("%s has %q and counts %s, want %q", each.label, got, count, each.want)
		}
	}
}

var episodeTitle = regexp.MustCompile(`<a class="title"[^>]*title="Episode (\d)"`)

// start has an episode among those in progress there.
func start(l apptest.Podcasts, n int) {
	l.Casts.Set(n, "playingStatus", pocketcasts.StatusInProgress)
	l.Casts.Started = append(l.Casts.Started, apptest.UUID(n))
}

func TestInProgressAndUnplayed(t *testing.T) {
	l := apptest.WithPodcasts(t)
	l.Casts.UpNext = []string{apptest.UUID(3)}
	start(l, 2)
	start(l, 4)
	l.Again(false)
	l.Changed()
	queued(l, "3", "24", "1234", "1234")

	// Played there, by the list it is on or by its own state once it has left.
	l.Casts.Started = []string{apptest.UUID(2)}
	l.Casts.Set(4, "playingStatus", pocketcasts.StatusPlayed)
	l.Casts.Set(1, "playingStatus", pocketcasts.StatusPlayed)
	l.Again(false)
	l.IsWatch(3, "watched")
	queued(l, "3", "2", "23", "23")

	// The last one leaves by its own state too, as the empty list says nothing.
	l.Casts.Started = nil
	l.Casts.Fresh = []string{apptest.UUID(1)}
	l.Casts.Set(2, "playingStatus", pocketcasts.StatusUnplayed)
	l.Again(false)
	queued(l, "3", "", "3", "3")
	l.Changed()
}

func TestArchivedEpisodesAreLeftOut(t *testing.T) {
	l := apptest.WithPodcasts(t)
	l.Casts.UpNext = []string{apptest.UUID(3)}
	start(l, 2)
	start(l, 4)
	l.Casts.Set(4, "isDeleted", true)
	l.Again(false)
	queued(l, "3", "2", "123", "123")

	// Its place in the lists doesn't matter, nor does an answer that doesn't say.
	l.Casts.Set(1, "isDeleted", true)
	l.Casts.Set(2, "isDeleted", true)
	l.Again(false)
	queued(l, "3", "", "3", "3")
	for n := range 4 {
		l.Casts.Set(n+1, "isDeleted", nil)
	}
	l.Do(`UPDATE episodes SET asked = 0`)
	l.Again(false)
	queued(l, "3", "", "3", "3")
	if page := l.Page("/podcasts"); !strings.Contains(page, "Episode 1") || !strings.Contains(page, "Episode 2") {
		t.Errorf("got %s", page)
	}

	// Taking it out of the archive there brings it back.
	l.Casts.Set(2, "isDeleted", false)
	l.Again(false)
	queued(l, "3", "2", "23", "23")

	// Only its own state says so once it is on no list.
	l.Casts.Started, l.Casts.Fresh = []string{apptest.UUID(4)}, []string{apptest.UUID(1)}
	l.Casts.Set(2, "isDeleted", true)
	l.Again(false)
	queued(l, "3", "", "3", "3")
	l.IsWatch(4, "")

	// Up Next and what was listened to say so as well.
	l.Casts.Played = []string{apptest.UUID(2)}
	l.Casts.Set(2, "isDeleted", false)
	l.Casts.Set(2, "playedUpTo", 60)
	row := fmt.Sprintf(`"uuid":"%s","title":"Episode 3","podcast":"%s"`, apptest.UUID(3), apptest.UUID(100))
	l.Casts.Say("/up_next/list", `{"serverModified":5000,"episodes":[{`+row+`}],"episodeSync":[{"uuid":"`+apptest.UUID(3)+`","isDeleted":true}]}`, 0)
	l.Casts.Say("/user/episode", "", http.StatusNotFound)
	l.Again(false)
	queued(l, "3", "2", "", "23")
}

func TestInProgressKeepsWhatAWrongAnswerLeavesOut(t *testing.T) {
	l := apptest.WithPodcasts(t)
	l.Casts.Fresh = nil
	start(l, 1)
	start(l, 2)
	l.Again(false)
	queued(l, "", "12", "12", "12")
	one := `{"uuid":"` + apptest.UUID(2) + `","playingStatus":2}`
	for _, each := range []struct {
		answer string
		code   int
	}{{"", http.StatusBadGateway}, {`{}`, 0}, {`{"episodes":null}`, 0}, {`{"episodes":[]}`, 0}, {`{"episodes":[],"total":0}`, 0}, {`{"episodes":[7,` + one + `]}`, 0}, {`{"episodes":[` + one + `],"total":2}`, 0}} {
		l.Casts.Say("/user/in_progress", each.answer, each.code)
		l.App.PocketCasts.Reset()
		l.App.PocketCasts.Sync(t.Context())
		queued(l, "", "12", "12", "12")
	}
	l.Casts.Say("/user/in_progress", `{"episodes":[`+one+`],"total":1}`, 0)
	l.Again(false)
	queued(l, "", "2", "2", "2")
}

func TestPlayingAnEpisodeHereTakesItOutOfQueue(t *testing.T) {
	l := apptest.WithPodcasts(t)
	l.Casts.UpNext = []string{apptest.UUID(1)}
	start(l, 1)
	l.Again(false)
	queued(l, "1", "1", "12", "12")
	l.Watch("3", "watched")
	queued(l, "", "", "2", "2")

	// Nor does it come back while Pocket Casts still says how it was.
	l.Again(false)
	queued(l, "", "", "2", "2")
}

func TestStartingAnEpisodeHerePutsItInProgress(t *testing.T) {
	l := apptest.WithPodcasts(t)
	l.Again(false)
	queued(l, "", "", "12", "12")
	place(l, "130", "")
	queued(l, "", "1", "12", "12")
	l.Again(false)
	queued(l, "", "1", "12", "12")
	place(l, "3719", "1")
	queued(l, "", "", "2", "2")

	// What is in Queue without a sign-in is the same, but for playlists.
	l.Do(`DELETE FROM settings WHERE name = '` + apptest.PodcastToken + `'`)
	place(l, "130", "")
	l.Watch("4", "later")
	queued(l, "2", "", "2", "2")
}

func TestUnfinishedEpisodesAreAskedAboutHoweverOld(t *testing.T) {
	l := apptest.WithPodcasts(t)
	l.Casts.Fresh = nil
	start(l, 1)
	start(l, 2)
	l.Again(false)
	l.Do(`UPDATE items SET at = 1000 WHERE source = 'podcast'`)
	l.Do(`UPDATE episodes SET asked = 1000`)
	l.Casts.Say("/user/in_progress", `{"episodes":[]}`, 0)
	l.Casts.Set(1, "playingStatus", pocketcasts.StatusPlayed)
	l.Casts.Set(2, "isDeleted", true)
	l.Send(false)
	queued(l, "", "", "", "")
}
