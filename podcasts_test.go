package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// testPocketCasts is an account of made-up shows, answering as Pocket Casts does.
type testPocketCasts struct {
	sync.Mutex
	answers  map[string]string // What to say instead, by path.
	codes    map[string]int    // Which status to say it with.
	episodes map[string]object
	asked    []string // Every path asked for.
	changes  []string // What was sent to change something.

	fresh, played, starred, upNext []string
	playlists, shows               []object

	access, refresh int    // Which token is the current one.
	pairing         string // The error while a sign-in waits, or "" once it is approved.
}

func uuid(n int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012d", n) }

func (c *testPocketCasts) say(path, answer string, code int) {
	c.Lock()
	defer c.Unlock()
	if delete(c.answers, path); answer != "" || code != 0 {
		c.answers[path] = answer
	}
	c.codes[path] = code
}

func (c *testPocketCasts) set(n int, name string, value any) {
	c.Lock()
	defer c.Unlock()
	c.episodes[uuid(n)][name] = value
}

func (c *testPocketCasts) list(uuids []string) []object {
	episodes := []object{}
	for _, each := range uuids {
		episodes = append(episodes, c.episodes[each])
	}
	return episodes
}

func (c *testPocketCasts) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.Lock()
	defer c.Unlock()
	path := r.URL.Path
	c.asked = append(c.asked, path)
	if r.Method != http.MethodPost || r.Header.Get("User-Agent") != "today" {
		w.WriteHeader(http.StatusTeapot)
		return
	}
	content, _ := io.ReadAll(r.Body)
	var body struct {
		GrantType, RefreshToken string
		Device                  string `json:"device_code"`
		UUID                    string
	}
	json.Unmarshal(content, &body)
	if path != "/user/token" && path != "/device/authorize" && r.Header.Get("Authorization") != fmt.Sprintf("Bearer access-%d", c.access) {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if answer, ok := c.answers[path]; ok {
		if c.codes[path] != 0 {
			w.WriteHeader(c.codes[path])
		}
		io.WriteString(w, answer)
		return
	}
	say := func(answer any) { json.NewEncoder(w).Encode(answer) }
	switch path {
	case "/device/authorize":
		say(object{"device_code": "secret-device", "user_code": "ABCD-1234", "verification_uri": "https://pocketcasts.com/pair", "expires_in": 1800, "interval": 0})
	case "/user/token":
		if body.Device != "" {
			if c.pairing != "" {
				w.WriteHeader(http.StatusBadRequest)
				say(object{"error": c.pairing, "email": "reader@example.com"})
				return
			}
		} else if body.GrantType != "refresh_token" || body.RefreshToken != fmt.Sprintf("refresh-%d", c.refresh) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		c.access++
		c.refresh++
		say(object{"accessToken": fmt.Sprintf("access-%d", c.access), "refreshToken": fmt.Sprintf("refresh-%d", c.refresh), "expiresIn": 3600})
	case "/user/new_releases":
		say(object{"episodes": c.list(c.fresh), "total": len(c.fresh)})
	case "/user/history":
		say(object{"episodes": c.list(c.played)})
	case "/user/starred":
		say(object{"episodes": c.list(c.starred)})
	case "/up_next/list":
		byID := object{}
		for _, e := range c.list(c.upNext) {
			byID[e["uuid"].(string)] = object{"podcast": e["podcastUuid"], "title": e["title"], "url": e["url"], "published": e["published"]}
		}
		say(object{"episodes": byID, "order": c.upNext, "serverModified": 1000 + len(c.changes)})
	case "/user/podcast/list":
		say(object{"podcasts": c.shows})
	case "/user/playlist/list":
		say(object{"playlists": c.playlists})
	case "/user/episode":
		if e := c.episodes[body.UUID]; e != nil {
			say(e)
		} else {
			w.WriteHeader(http.StatusNotFound)
		}
	default:
		c.changes = append(c.changes, path+" "+strings.TrimSpace(string(content)))
	}
}

type podcastsTest struct {
	listsTest
	casts *testPocketCasts
	due   *podcastReadings
}

// testPodcasts has two new episodes as items 3 and 4, of one show, once it syncs. Two older ones, 3 and
// 4 there, aren't held until something names them.
func testPodcasts(t *testing.T) podcastsTest {
	c := &testPocketCasts{answers: map[string]string{}, codes: map[string]int{}, episodes: map[string]object{}, playlists: []object{}, shows: []object{}, fresh: []string{uuid(1), uuid(2)}}
	for n := 1; n <= 4; n++ {
		c.episodes[uuid(n)] = object{
			"uuid": uuid(n), "title": fmt.Sprintf("Episode %d", n), "podcastUuid": uuid(100), "podcastTitle": "A Show",
			"published": time.Now().Add(-time.Duration(n) * time.Minute).UTC().Format(time.RFC3339), "url": fmt.Sprintf("https://audio.example/%d.mp3", n),
			"duration": 60 * 62, "playedUpTo": 0, "playingStatus": statusUnplayed, "starred": false,
		}
	}
	server := httptest.NewServer(c)
	real := pocketCastsAPI
	pocketCastsAPI = server.URL
	l := testLists(t)
	t.Cleanup(func() { server.Close(); pocketCastsAPI = real })
	l.app.podcasts = newPocketCasts(l.app.store)
	if err := l.app.store.setSetting(t.Context(), podcastToken, "refresh-0"); err != nil {
		t.Fatal(err)
	}
	return podcastsTest{l, c, &podcastReadings{}}
}

// again syncs with everything due.
func (t podcastsTest) again(wantError bool) {
	t.Helper()
	*t.due = podcastReadings{}
	t.send(wantError)
}

// send syncs as a press does.
func (t podcastsTest) send(wantError bool) {
	t.Helper()
	if err := t.app.syncPodcastsOnce(t.Context(), t.due); (err != nil) != wantError {
		t.Fatalf("got %v", err)
	}
}

// settle makes what was sent long enough ago for Pocket Casts to be believed over it.
func (t podcastsTest) settle() { t.do(`UPDATE synced SET sent = 0`) }

func (t podcastsTest) changed(want ...string) {
	t.Helper()
	t.casts.Lock()
	defer t.casts.Unlock()
	if !slices.Equal(t.casts.changes, want) {
		t.Errorf("sent %q, want %q", t.casts.changes, want)
	}
	t.casts.changes = nil
}

func (t podcastsTest) isWatch(id int64, want string) {
	t.Helper()
	if got := t.item(id).Watch; got != want {
		t.Errorf("item %d is %q, want %q", id, got, want)
	}
}

func (t podcastsTest) token() string {
	t.Helper()
	token, err := t.app.store.setting(t.Context(), podcastToken)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

// captureLog has what is logged.
func captureLog(t *testing.T) *bytes.Buffer {
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return &logged
}

func TestPodcastSignIn(t *testing.T) {
	for _, test := range []struct{ pairing, state, shows string }{
		{"", "connected", "Pocket Casts Is Connected"},
		{"access_denied", "refused", "The Sign-In Was Refused"},
		{"expired_token", "expired", "The Code Expired"},
		{"invalid_client", "failed", "Pocket Casts Didn"},
	} {
		t.Run(test.state, func(t *testing.T) {
			l := testPodcasts(t)
			logged := captureLog(t)
			l.do(`DELETE FROM settings WHERE name = '` + podcastToken + `'`)
			l.app.podcasts.least = 20 * time.Millisecond
			l.casts.pairing = "authorization_pending"
			if page := l.page("/podcasts"); !strings.Contains(page, `action="/podcasts/connect"`) || strings.Contains(page, "Connect YouTube") {
				t.Errorf("got %s", page)
			}
			if code := l.post("/podcasts/connect", nil); code != http.StatusSeeOther {
				t.Fatalf("got %d", code)
			}
			page := l.page("/podcasts/connect")
			for _, want := range []string{"ABCD-1234", `href="https://pocketcasts.com/pair"`, "data-waiting", "data-copy hidden"} {
				if !strings.Contains(page, want) {
					t.Errorf("no %s in %s", want, page)
				}
			}
			if strings.Contains(page, "secret-device") {
				t.Error("the page has the device's code")
			}
			l.post("/podcasts/connect", nil) // Pressing it again keeps the code already shown.
			l.casts.Lock()
			if n := strings.Count(strings.Join(l.casts.asked, " "), "/device/authorize"); n != 1 {
				t.Errorf("asked for %d codes", n)
			}
			l.casts.pairing = test.pairing
			l.casts.Unlock()
			for range 200 {
				if l.app.podcasts.pair().State != "waiting" {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			if page := l.page("/podcasts/connect"); l.app.podcasts.pair().State != test.state || !strings.Contains(page, test.shows) || strings.Contains(page, "ABCD") || strings.Contains(page, "data-waiting") || strings.Contains(page, "Try Again") != (test.state != "connected") {
				t.Errorf("got %q and %s", l.app.podcasts.pair().State, page)
			}
			if want := map[bool]string{true: "refresh-1"}[test.state == "connected"]; l.token() != want {
				t.Errorf("kept %q", l.token())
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
	l := testPodcasts(t)
	l.do(`DELETE FROM settings WHERE name = '` + podcastToken + `'`)
	l.app.podcasts.least = 10 * time.Millisecond
	l.casts.pairing = "authorization_pending"
	l.casts.say("/device/authorize", `{"device_code":"d","user_code":"C","verification_uri":"https://pocketcasts.com/pair","expires_in":"1"}`, 0)
	l.post("/podcasts/connect", nil)
	time.Sleep(1200 * time.Millisecond)
	if page := l.page("/podcasts/connect"); !strings.Contains(page, "The Code Expired") {
		t.Errorf("got %s", page)
	}
}

func TestPodcastSignInOnlyLinksToPocketCasts(t *testing.T) {
	l := testPodcasts(t)
	l.do(`DELETE FROM settings WHERE name = '` + podcastToken + `'`)
	for _, link := range []string{"", "http://pocketcasts.com/pair", "https://pocketcasts.com.example/pair", "https://pocketcasts.com@example.com/pair", "https://example.com/pocketcasts.com", "javascript:alert(1)"} {
		l.casts.say("/device/authorize", `{"device_code":"d","user_code":"C","verification_uri":"`+link+`"}`, 0)
		l.post("/podcasts/connect", nil)
		page := l.page("/podcasts/connect")
		if !strings.Contains(page, "Pocket Casts Didn") || link != "" && strings.Contains(page, link) {
			t.Errorf("%s: got %s", link, page)
		}
	}
	for _, answer := range []string{`{}`, `[]`, `not JSON`, `{"device_code":7}`} {
		l.casts.say("/device/authorize", answer, 0)
		l.post("/podcasts/connect", nil)
		if state := l.app.podcasts.pair().State; state != "failed" {
			t.Errorf("%s: got %q", answer, state)
		}
	}
}

func TestPodcastTokenIsReplaced(t *testing.T) {
	l := testPodcasts(t)
	l.again(false)
	if l.token() != "refresh-1" {
		t.Errorf("kept %q", l.token())
	}
	// An access token refused early is replaced, and what was asked is asked again.
	l.casts.access = 50
	l.again(false)
	if l.token() != "refresh-2" {
		t.Errorf("kept %q", l.token())
	}

	// The reader needn't connect again when it only can't be reached.
	l.app.podcasts.access = ""
	for _, code := range []int{http.StatusBadGateway, http.StatusOK} {
		l.casts.say("/user/token", "{}", code)
		l.again(true)
	}
	real := pocketCastsAPI
	pocketCastsAPI = "http://127.0.0.1:1"
	l.again(true)
	pocketCastsAPI = real
	if l.token() != "refresh-2" || strings.Contains(l.page("/podcasts"), "Connect Pocket Casts") {
		t.Errorf("kept %q", l.token())
	}

	// But must when it is refused, which leaves everything here.
	l.casts.say("/user/token", `{"error":"invalid_grant"}`, http.StatusBadRequest)
	if err := l.app.syncPodcastsOnce(t.Context(), &podcastReadings{}); !errors.Is(err, errConnect) {
		t.Errorf("got %v", err)
	}
	if page := l.page("/podcasts"); l.token() != "" || !strings.Contains(page, "Connect Pocket Casts") || !strings.Contains(page, "Episode 1") {
		t.Errorf("kept %q and got %s", l.token(), page)
	}
}

func TestPodcastsSlowDown(t *testing.T) {
	l := testPodcasts(t)
	l.casts.say("/user/new_releases", "", http.StatusTooManyRequests)
	l.again(true)
	asked := len(l.casts.asked)
	l.again(true)
	if len(l.casts.asked) != asked {
		t.Errorf("asked for %q", l.casts.asked[asked:])
	}
	p := l.app.podcasts
	for _, test := range []struct {
		after string
		want  time.Duration
	}{{"", 2 * time.Minute}, {"600", 10 * time.Minute}, {"soon", 8 * time.Minute}, {"99999999999", 24 * time.Hour}} {
		p.slowDown(test.after)
		if left := time.Until(p.resume); left > test.want || left < test.want-time.Second {
			t.Errorf("%q: waits %s, want %s", test.after, left, test.want)
		}
	}
	for range 10 {
		p.slowDown("")
	}
	if p.pause != longestPause {
		t.Errorf("waits %s", p.pause)
	}
}

func TestNewEpisodes(t *testing.T) {
	l := testPodcasts(t)
	l.again(false)
	l.changed()
	i := l.item(3)
	if i.Source != "podcast" || i.ExternalID != uuid(1) || i.URL != episodeURL+uuid(1) || i.Section != "A Show" || i.Show != uuid(100) || i.Length != 3720 {
		t.Errorf("got %+v", i)
	}
	page := l.page("/podcasts")
	for _, want := range []string{"<title>Podcasts · Today</title>", `<body class="thumbnails `, "1 Hr 2 Min", "Episode 1", "Episode 2", i.Artwork(), `title="Played"`, `title="Queue"`, `title="Save"`} {
		if !strings.Contains(page, want) {
			t.Errorf("no %s in %s", want, page)
		}
	}
	for _, not := range []string{"Connect", "Watched", "Add Playlist", "i.ytimg.com"} {
		if strings.Contains(page, not) {
			t.Errorf("%s in %s", not, page)
		}
	}
	if page := l.page("/youtube"); strings.Contains(page, "Episode 1") || !strings.Contains(page, "A video") {
		t.Errorf("got %s", page)
	}

	// Later answers add nothing twice, and one missing something takes nothing away.
	l.casts.set(1, "title", "Episode 1, Again")
	l.casts.set(1, "duration", nil)
	delete(l.casts.episodes[uuid(1)], "podcastTitle")
	l.again(false)
	if i := l.item(3); i.Title != "Episode 1, Again" || i.Length != 3720 || i.Section != "A Show" || l.count(`SELECT COUNT(*) FROM items WHERE source = 'podcast'`) != 2 {
		t.Errorf("got %+v", i)
	}
}

func TestEpisodesWithWrongFields(t *testing.T) {
	l := testPodcasts(t)
	good := fmt.Sprintf(`{"uuid":"%s","title":"Good","podcastUuid":"%s","podcastTitle":"A Show","published":"2026-01-02T03:04:05Z","duration":"90","playingStatus":"3"}`, uuid(7), uuid(100))
	l.casts.say("/user/new_releases", `{"total":"many","episodes":[null,7,"text",{},{"uuid":"../../elsewhere"},{"uuid":"`+uuid(8)+`","title":["wrong"]},{"uuid":"`+uuid(9)+`"},
		{"uuid":"`+uuid(6)+`","title":"A file","podcastUuid":"`+userFiles+`"},`+good+`]}`, 0)
	l.again(false)
	items, err := l.app.store.items(t.Context(), "source = 'podcast'")
	if err != nil || len(items) != 1 || items[0].Title != "Good" || items[0].Length != 90 || items[0].Watch != "watched" {
		t.Errorf("got %+v, %v", items, err)
	}
	for _, answer := range []string{`{}`, `[]`, `null`, `{"episodes":null}`, `{"episodes":{}}`, `<html>`, ``} {
		for _, path := range []string{"/user/new_releases", "/up_next/list", "/user/starred", "/user/history"} {
			if answer == `{"episodes":{}}` && path == "/up_next/list" {
				continue // Up Next is empty.
			}
			l.casts.Lock()
			l.casts.answers = map[string]string{path: answer}
			l.casts.Unlock()
			l.again(true)
		}
	}
	if l.count(`SELECT COUNT(*) FROM items WHERE source = 'podcast' AND title = 'Good'`) != 1 {
		t.Error("lost an episode")
	}
}

func TestOnePartFailingLeavesTheRest(t *testing.T) {
	l := testPodcasts(t)
	l.casts.upNext = []string{uuid(3)}
	l.casts.say("/user/new_releases", "", http.StatusInternalServerError)
	l.casts.say("/user/playlist/list", "", http.StatusBadGateway)
	l.again(true)
	if page := l.page("/queue/up-next"); !strings.Contains(page, "Episode 3") {
		t.Errorf("got %s", page)
	}
	if page := l.page("/"); !strings.Contains(page, "A story") {
		t.Errorf("got %s", page)
	}
}

func TestUpNextOnlyTakesInAtFirst(t *testing.T) {
	l := testPodcasts(t)
	l.casts.upNext = []string{uuid(3), uuid(1)}
	l.casts.starred = []string{uuid(2)}
	l.casts.set(2, "starred", true)
	l.casts.set(2, "playingStatus", statusInProgress)
	l.casts.set(4, "playingStatus", statusPlayed)
	l.casts.fresh = append(l.casts.fresh, uuid(4))
	l.again(false)
	l.changed()
	l.isWatch(3, "later")
	l.isWatch(4, "") // One in progress is neither.
	l.isWatch(5, "watched")
	l.rated(4, 1)
	page := l.page("/queue/up-next")
	if !strings.Contains(page, "Episode 1") || !strings.Contains(page, "Episode 3") || strings.Contains(page, "Episode 2") {
		t.Errorf("got %s", page)
	}
}

func TestUpNextShapes(t *testing.T) {
	row := func(n int, withID bool) string {
		id := ""
		if withID {
			id = `"uuid":"` + uuid(n) + `",`
		}
		return fmt.Sprintf(`{%s"title":"Episode %d","podcast":"%s","url":"https://audio.example/%d.mp3","published":"2026-01-02T03:04:05Z"}`, id, n, uuid(100), n)
	}
	for name, answer := range map[string]string{
		"by ID with an order":    `{"serverModified":"5","order":["` + uuid(1) + `","` + uuid(3) + `"],"episodes":{"` + uuid(1) + `":` + row(1, false) + `,"` + uuid(3) + `":` + row(3, false) + `}}`,
		"by ID without an order": `{"serverModified":5,"episodes":{"` + uuid(1) + `":` + row(1, false) + `,"` + uuid(3) + `":` + row(3, false) + `}}`,
		"a list":                 `{"serverModified":5,"episodes":[` + row(1, true) + `,` + row(3, true) + `]}`,
	} {
		t.Run(name, func(t *testing.T) {
			l := testPodcasts(t)
			l.casts.say("/up_next/list", answer, 0)
			l.again(false)
			if page := l.page("/queue/up-next"); strings.Count(page, "<article") != 2 || !strings.Contains(page, "Episode 1") || !strings.Contains(page, "Episode 3") {
				t.Errorf("got %s", page)
			}
		})
	}
}

func TestUpNextKeepsWhatAPartialAnswerLeavesOut(t *testing.T) {
	l := testPodcasts(t)
	l.casts.upNext = []string{uuid(1), uuid(2)}
	l.again(false)
	l.isWatch(3, "later")
	for _, answer := range []string{
		`{"episodes":{},"order":[],"serverModified":2000}`,
		`{"episodes":[],"serverModified":2000}`,
		`{"episodes":{"` + uuid(2) + `":{"title":"Episode 2"}},"order":["` + uuid(1) + `","` + uuid(2) + `"],"serverModified":2000}`,
		`{"episodes":[{"uuid":"` + uuid(2) + `"},7],"serverModified":2000}`,
		`{"episodes":[{"uuid":"` + uuid(2) + `"}]}`,
		`{"episodes":[{"uuid":"` + uuid(2) + `"}],"serverModified":1000}`,
	} {
		l.casts.say("/up_next/list", answer, 0)
		l.again(false)
		l.isWatch(3, "later")
		l.isWatch(4, "later")
	}
	l.casts.say("/up_next/list", "", 0)
	l.casts.changes = []string{"something elsewhere"}
	l.casts.upNext = []string{uuid(2)}
	l.again(false)
	l.isWatch(3, "")
	l.isWatch(4, "later")

	// One played there leaves Queue, even when that empties Up Next.
	l.casts.upNext = nil
	l.casts.set(2, "playingStatus", statusPlayed)
	l.again(false)
	l.isWatch(4, "watched")
}

func TestQueueingAnEpisode(t *testing.T) {
	l := testPodcasts(t)
	l.again(false)
	l.casts.set(1, "playedUpTo", 77)
	l.casts.set(1, "playingStatus", statusInProgress)
	published := l.casts.episodes[uuid(1)]["published"]
	l.watch("3", "later")
	l.send(false)
	l.changed(fmt.Sprintf(`/up_next/play_last {"episode":{"podcast":"%s","published":"%s","title":"Episode 1","url":"https://audio.example/1.mp3","uuid":"%s"},"version":2}`, uuid(100), published, uuid(1)))
	l.send(false)
	l.changed() // It is sent once.
	if len(l.youtube.changes) != 0 || !strings.Contains(l.page("/queue/up-next"), "Episode 1") {
		t.Errorf("asked YouTube for %v", l.youtube.changes)
	}

	// Playing it keeps the position, and takes it out of Up Next.
	l.watch("3", "watched")
	l.send(false)
	l.changed(
		fmt.Sprintf(`/sync/update_episode {"duration":3720,"podcast":"%s","position":77,"status":3,"uuid":"%s"}`, uuid(100), uuid(1)),
		fmt.Sprintf(`/up_next/remove {"uuids":["%s"],"version":2}`, uuid(1)))
	l.casts.set(1, "playingStatus", statusPlayed)
	l.watch("3", "")
	l.send(false)
	l.changed(fmt.Sprintf(`/sync/update_episode {"duration":3720,"podcast":"%s","position":77,"status":2,"uuid":"%s"}`, uuid(100), uuid(1)))
}

func TestEpisodeAlreadyInUpNextIsNotAddedAgain(t *testing.T) {
	l := testPodcasts(t)
	l.again(false)
	l.casts.upNext = []string{uuid(1), uuid(2)} // It was added there since, and adding it again would move it.
	l.watch("3", "later")
	l.send(false)
	l.changed()
	l.isWatch(3, "later")
}

func TestQueueWaitsUntilUpNextIsKnown(t *testing.T) {
	l := testPodcasts(t)
	l.again(false)
	l.casts.say("/up_next/list", "", http.StatusBadGateway)
	l.watch("3", "later")
	l.send(true)
	l.changed()
	l.casts.say("/up_next/list", "", 0)
	l.casts.say("/user/episode", `{"uuid":"`+uuid(1)+`"}`, 0)
	l.watch("4", "watched") // Its position isn't in the answer, so sending could lose it.
	l.send(true)
	if l.count(`SELECT COUNT(*) FROM unsent WHERE kind = 'played' AND item_id = 4`) != 1 {
		t.Error("didn't keep the press")
	}
	l.isWatch(4, "watched")
}

func TestRefusedEpisodeIsNotSentAgain(t *testing.T) {
	l := testPodcasts(t)
	l.again(false)
	l.casts.say("/up_next/play_last", "", http.StatusBadRequest)
	l.watch("3", "later")
	l.watch("2", "later")
	l.send(false)
	asked := len(l.casts.asked)
	l.send(false)
	if len(l.casts.asked) != asked {
		t.Errorf("asked for %q", l.casts.asked[asked:])
	}
	const line = "Pocket Casts refused to add to Up Next: Episode 1<"
	for path, want := range map[string]bool{"/queue": true, "/queue/podcast": true, "/queue/up-next": true, "/queue/youtube": false, "/queue/playlist": false} {
		if page := l.page(path); strings.Contains(page, line) != want {
			t.Errorf("%s: got %s", path, page)
		}
	}
}

func TestPlayedAndStarredBothWays(t *testing.T) {
	l := testPodcasts(t)
	l.again(false)
	l.casts.played = []string{uuid(1), uuid(2)}
	l.casts.set(1, "playingStatus", statusPlayed)
	l.casts.set(2, "playingStatus", statusInProgress)
	l.casts.starred = []string{uuid(1)}
	l.casts.set(1, "starred", true)
	l.again(false)
	l.changed()
	l.isWatch(3, "watched")
	l.isWatch(4, "")
	l.rated(3, 1)

	// An empty list of stars says nothing, but the episode itself does.
	l.casts.starred = nil
	l.casts.set(1, "playingStatus", statusUnplayed)
	l.casts.say("/user/episode", "", http.StatusInternalServerError)
	l.casts.played, l.casts.fresh = nil, []string{uuid(2)}
	l.again(true)
	l.rated(3, 1)
	l.isWatch(3, "watched")
	l.casts.say("/user/episode", "", 0)
	l.casts.set(1, "starred", false)
	l.do(`UPDATE episodes SET asked = 0`)
	l.again(false)
	l.rated(3, 0)
	l.isWatch(3, "")

	star := func(on bool) string {
		return fmt.Sprintf(`/sync/update_episode_star {"podcast":"%s","star":%t,"uuid":"%s"}`, uuid(100), on, uuid(2))
	}
	l.presses("/item/4/rating", url.Values{"value": {"1"}})
	l.send(false)
	l.changed(star(true))
	l.again(false) // Pocket Casts still says otherwise, as it can take a while.
	l.rated(4, 1)
	l.presses("/item/4/rating", url.Values{"value": {"-1"}})
	l.send(false)
	l.changed(star(false))
	l.settle()
	l.again(false)
	l.rated(4, -1) // A dislike is only here, and no star doesn't clear it.
	l.changed()
}

func TestPodcastPlaylists(t *testing.T) {
	l := testPodcasts(t)
	in := func(ns ...int) (rows []object) {
		for _, n := range ns {
			rows = append(rows, object{"episode": uuid(n), "podcast": uuid(100), "title": fmt.Sprintf("Episode %d", n), "published": l.casts.episodes[uuid(n)]["published"]})
		}
		return rows
	}
	mine := object{"uuid": uuid(200), "title": "Mine", "manual": true, "episodes": in(1, 3), "episodeOrder": []string{uuid(3), uuid(1)}, "sortType": 9}
	l.casts.playlists = []object{mine,
		{"uuid": uuid(201), "title": "Smart", "manual": false, "allPodcasts": true, "unplayed": true},
		{"uuid": uuid(202), "title": "Unmarked"},
		{"uuid": uuid(203), "title": "Gone", "manual": true, "isDeleted": true}}
	l.casts.upNext = []string{uuid(1), uuid(2)}
	l.again(false)
	l.changed()
	path := l.list("Mine").Address()
	names := func(page string) string {
		var names []string
		for _, line := range strings.Split(page, "<article")[1:] {
			_, after, _ := strings.Cut(line, `title="Episode `)
			names = append(names, after[:1])
		}
		return strings.Join(names, "")
	}
	page := l.page(path)
	if names(page) != "31" || !strings.Contains(page, "Read Only") {
		t.Errorf("got %s", page)
	}
	for _, not := range []string{"Add Playlist", "Rename", "Delete", `aria-label="Move To"`, "Smart", "Unmarked", "Gone", "Connect"} {
		if strings.Contains(page, not) {
			t.Errorf("%s in %s", not, page)
		}
	}
	for sort, want := range map[int]string{sortNewest: "13", sortOldest: "31"} {
		mine["sortType"] = sort
		l.again(false)
		if got := names(l.page(path)); got != want {
			t.Errorf("sorted by %d: got %s, want %s", sort, got, want)
		}
	}

	// Everything has both services' items once each, and each service's page only its own.
	l.watch("2", "later")
	for path, want := range map[string][]string{"/queue": {"A video", "Episode 1", "Episode 2", "Episode 3"}, "/queue/podcast": {"Episode 1", "Episode 2", "Episode 3"}, "/queue/youtube": {"A video"}, "/queue/up-next": {"Episode 1", "Episode 2"}} {
		page := l.page(path)
		if strings.Count(page, "<article") != len(want) {
			t.Errorf("%s: got %s", path, page)
		}
		for _, title := range want {
			if !strings.Contains(page, `title="`+title+`"`) {
				t.Errorf("%s: no %s", path, title)
			}
		}
	}
	var places []string
	for _, link := range sideLink.FindAllStringSubmatch(sidebar.FindString(l.page("/queue")), -1) {
		places = append(places, link[3]+" "+link[4])
	}
	if want := []string{"Everything 4", "YouTube 1", "Today 1", "Pocket Casts 3", "Up Next 2", "Mine 2"}; !slices.Equal(places, want) {
		t.Errorf("got %q", places)
	}

	// Nothing wrong or missing empties a playlist, but emptying it there does.
	for _, answer := range []string{`{}`, `{"playlists":null}`, `{"playlists":[]}`, `[]`, `{"playlists":[{"title":"Mine","manual":true}]}`,
		`{"playlists":[{"uuid":"` + uuid(200) + `","title":"Mine","manual":true}]}`,
		`{"playlists":[{"uuid":"` + uuid(200) + `","title":"Mine","manual":true,"episodes":[]}]}`,
		`{"playlists":[{"uuid":"` + uuid(200) + `","title":"Mine","manual":true,"episodes":[{"episode":"` + uuid(1) + `"}],"episodeOrder":["` + uuid(1) + `","` + uuid(3) + `"]}]}`} {
		l.casts.say("/user/playlist/list", answer, 0)
		*l.due = podcastReadings{}
		l.app.syncPodcastsOnce(t.Context(), l.due)
		if got := len(names(l.page(path))); got != 2 {
			t.Errorf("%s: left %d", answer, got)
		}
	}
	l.casts.say("/user/playlist/list", "", 0)
	mine["episodes"], mine["episodeOrder"] = []object{}, []string{}
	l.again(false)
	if page := l.page(path); !strings.Contains(page, "This Playlist Is Empty") {
		t.Errorf("got %s", page)
	}
	l.casts.playlists = l.casts.playlists[1:]
	l.again(false)
	if l.count(`SELECT COUNT(*) FROM lists WHERE service = 'podcast'`) != 0 {
		t.Error("kept a deleted playlist")
	}
}

func TestPodcastPlaylistsAreNotChanged(t *testing.T) {
	l := testPodcasts(t)
	l.casts.playlists = []object{{"uuid": uuid(200), "title": "Mine", "manual": true, "episodes": []object{{"episode": uuid(1), "podcast": uuid(100), "title": "Episode 1"}}, "episodeOrder": []string{uuid(1)}}}
	l.again(false)
	id := itoa(l.list("Mine").ID)
	for path, form := range map[string]url.Values{
		"/item/4/lists":            {"add": {id}},
		"/item/3/lists":            {"remove": {id}},
		"/lists/" + id + "/delete": {},
		"/lists/" + id + "/rename": {"title": {"Other"}},
		"/lists":                   {"service": {"podcast"}, "title": {"Other"}},
		"/item/3/move?from=" + id:  {"from": {id}, "to": {"0"}},
	} {
		if code := l.post(path, form); code < 400 {
			t.Errorf("%s: got %d", path, code)
		}
	}
	l.send(false)
	l.changed()
	if list := l.list("Mine"); list.Count != 1 {
		t.Errorf("got %+v", list)
	}
}

func TestPodcastsNotConnected(t *testing.T) {
	l := testPodcasts(t)
	l.do(`DELETE FROM settings WHERE name = '` + podcastToken + `'`)
	for _, path := range []string{"/podcasts", "/queue/podcast", "/queue/up-next"} {
		if page := l.page(path); !strings.Contains(page, "Connect Pocket Casts") || strings.Contains(page, "Connect YouTube") {
			t.Errorf("%s: got %s", path, page)
		}
	}
	if page := l.page("/youtube"); strings.Contains(page, "Connect") {
		t.Errorf("got %s", page)
	}
	if len(l.casts.asked) != 0 {
		t.Errorf("asked for %q", l.casts.asked)
	}
}

func TestSavingAnEpisode(t *testing.T) {
	l := testPodcasts(t)
	l.again(false)
	l.presses("/item/3/save", url.Values{"value": {"1"}})
	l.sync(false)
	if len(l.karakeep.bookmarks) != 1 {
		t.Errorf("got %v", l.karakeep.bookmarks)
	}
	l.rated(3, 1)
	if page := l.page("/saved"); !strings.Contains(page, "Episode 1") {
		t.Errorf("got %s", page)
	}
	if got := l.find("episode 1", "podcast"); len(got) != 1 {
		t.Errorf("found %q", got)
	}
}
