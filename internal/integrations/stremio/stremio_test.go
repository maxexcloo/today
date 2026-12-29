package stremio_test

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/integrations/stremio"
	"github.com/maxexcloo/today/internal/store"
)

// watchLog checks at the end that nothing logged has a secret.
func watchLog(t *testing.T) {
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() {
		log.SetOutput(os.Stderr)
		if strings.Contains(logged.String(), "hidden-") {
			t.Errorf("logged %s", &logged)
		}
	})
}

// kept is the key that is stored.
func kept(t *testing.T, l *apptest.Test) string {
	t.Helper()
	key, err := l.Store.Setting(t.Context(), apptest.StremioSetting)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// titles are what is stored from Stremio, by the ID it is stored under.
func titles(t *testing.T, l *apptest.Test) map[string]store.Item {
	t.Helper()
	items, err := l.Items(t.Context(), "source = 'stremio'")
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]store.Item{}
	for _, i := range items {
		found[i.ExternalID] = i
	}
	return found
}

func expectQueue(t *testing.T, l *apptest.Test, want ...string) {
	t.Helper()
	items, err := l.Store.Watchlist(t.Context())
	var got []string
	for _, i := range items {
		got = append(got, i.ExternalID)
	}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("Queue has %q, %v, want %q", got, err, want)
	}
}

// signIn posts the form, and gives the page it leads to.
func signIn(t *testing.T, l *apptest.Test, form url.Values) string {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/stremio/connect", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response := httptest.NewRecorder()
	l.Handler().ServeHTTP(response, request)
	if to := response.Header().Get("Location"); response.Code != http.StatusSeeOther || to != "/stremio/connect" {
		t.Fatalf("got %d to %q", response.Code, to)
	}
	page := l.Page("/stremio/connect")
	if strings.Contains(page, "hidden-") {
		t.Errorf("a secret is in %s", page)
	}
	return page
}

func TestSignIn(t *testing.T) {
	password := url.Values{"email": {" " + apptest.StremioEmail + " "}, "password": {apptest.StremioPassword}}
	key := url.Values{"authKey": {` "` + apptest.StremioKey + `" `}}
	for name, test := range map[string]struct {
		form         url.Values
		path, answer string
		code         int
		state, shows string
	}{
		"password":           {form: password, state: "connected", shows: "Stremio Is Connected"},
		"key":                {form: key, state: "connected", shows: "Stremio Is Connected"},
		"button":             {form: nil, state: "", shows: "<h2>Connect Stremio</h2>"},
		"wrong password":     {form: url.Values{"email": {apptest.StremioEmail}, "password": {"hidden-wrong"}}, state: "refused", shows: "The Sign-In Was Refused"},
		"no password":        {form: url.Values{"email": {apptest.StremioEmail}}, state: "refused", shows: "The Sign-In Was Refused"},
		"wrong key":          {form: url.Values{"authKey": {"hidden-wrong"}}, state: "refused", shows: "The Sign-In Was Refused"},
		"refused by status":  {password, "/api/login", "hidden-password", 401, "refused", "The Sign-In Was Refused"},
		"down":               {password, "/api/login", "hidden-password", 502, "failed", "Stremio Didn"},
		"no key given":       {password, "/api/login", `{"result":{"user":"hidden-user"}}`, 0, "failed", "Stremio Didn"},
		"unreadable":         {password, "/api/login", "hidden-password", 0, "failed", "Stremio Didn"},
		"key while down":     {key, "/api/datastoreGet", "hidden-key", 503, "failed", "Stremio Didn"},
		"key without answer": {key, "/api/datastoreGet", `{"result":null}`, 0, "failed", "Stremio Didn"},
	} {
		t.Run(name, func(t *testing.T) {
			l, c := apptest.WithStremio(t)
			watchLog(t)
			l.Do(`DELETE FROM settings WHERE name = '` + apptest.StremioSetting + `'`)
			if test.path != "" {
				c.Say(test.path, test.answer, test.code)
			}
			page := signIn(t, l, test.form)
			if state := l.App.Stremio.Pairing().State; state != test.state || !strings.Contains(page, test.shows) {
				t.Errorf("got %q and %s", state, page)
			}
			connected := test.state == "connected"
			if want := map[bool]string{true: apptest.StremioKey}[connected]; kept(t, l) != want {
				t.Errorf("kept %q", kept(t, l))
			}
			for _, field := range []string{`name="email"`, `name="password"`, `name="authKey"`} {
				if strings.Contains(page, field) == connected {
					t.Errorf("%s is wrong in %s", field, page)
				}
			}
			if connected && (!l.App.Stremio.Everything() || !strings.Contains(page, `href="/tv">Go to Stremio<`)) {
				t.Errorf("got %s", page)
			}
			if n := l.Count(`SELECT COUNT(*) FROM settings WHERE value LIKE '%hidden-password%' OR value LIKE '%hidden-reader%' OR value LIKE '%hidden-wrong%'`); n != 0 {
				t.Error("more than the key was kept")
			}
		})
	}
}

func TestSignInIsOnlyReadFromTheBody(t *testing.T) {
	l, c := apptest.WithStremio(t)
	l.Post("/stremio/connect?authKey=other", nil)
	if len(c.Asked) != 0 || l.App.Stremio.Pairing().State != "" {
		t.Errorf("asked for %q", c.Asked)
	}
}

func TestRedirectsAreNotFollowed(t *testing.T) {
	l, _ := apptest.WithStremio(t)
	watchLog(t)
	followed := false
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { followed = true }))
	defer elsewhere.Close()
	server := httptest.NewServer(http.RedirectHandler(elsewhere.URL, http.StatusTemporaryRedirect))
	defer server.Close()
	l.App.Stremio.API = server.URL
	l.Shows(true)
	signIn(t, l, url.Values{"email": {apptest.StremioEmail}, "password": {apptest.StremioPassword}})
	if followed || l.App.Stremio.Pairing().State != "failed" {
		t.Error("a redirect was followed")
	}
}

func TestSync(t *testing.T) {
	l, c := apptest.WithStremio(t)
	now := time.Now()
	playing := integration.Object{"timeOffset": 5, "duration": 10, "lastWatched": now.Add(-time.Minute).UTC().Format(time.RFC3339)}
	c.Library = append(c.Library,
		apptest.StremioTitle("series", "tt400", "Midway", 0, playing, integration.Object{"timesWatched": 2, "video_id": "tt400:2:3", "poster": "https://live.metahub.space/x"}),
		apptest.StremioTitle("movie", "tt401", "Not Added", 0, playing, integration.Object{"removed": true, "temp": true, "lastWatched": now.Add(-2 * time.Minute).UTC().Format(time.RFC3339)}),
		apptest.StremioTitle("movie", "tt402", "Deleted", 0, playing, integration.Object{"removed": true}),
		apptest.StremioTitle("movie", "tt403", "Only Opened", 0, integration.Object{"temp": true}),
		apptest.StremioTitle("movie", "tt404", "Watched", 0, integration.Object{"flaggedWatched": 1}),
		apptest.StremioTitle("movie", "tt405", "Finished", 0, integration.Object{"timesWatched": 1, "timeOffset": 10, "duration": 10}),
		apptest.StremioTitle("channel", "yt1", "A Channel", 0),
		apptest.StremioTitle("series", "kitsu:1/?#", "Elsewhere", 20, integration.Object{"poster": "https://images.metahub.space.example/x"}),
		apptest.StremioTitle("movie", "tmdb:1", "An Add-On's", 30, integration.Object{"poster": "https://image.tmdb.org/t/p/w500/x.jpg"}),
	)
	c.Videos["tt400"] = []string{
		`"text"`, `{"season":1}`,
		apptest.StremioVideo("tt400", 1, "Too Old", now.AddDate(0, 0, -31)), apptest.StremioVideo("tt400", 2, "Still to Come", now.Add(time.Hour)), apptest.StremioVideo("tt400", 3, "", now.Add(-time.Minute)),
		`{"id":"tt400:0:1","season":0,"episode":1,"released":"` + now.Add(-time.Minute).UTC().Format(time.RFC3339) + `"}`,
		`{"id":"tt400:1:4","season":1,"number":4,"title":"Its Title","thumbnail":"javascript:alert(1)","released":"` + now.Add(-time.Minute).UTC().Format(time.RFC3339) + `"}`,
	}
	l.Shows(false)
	found := titles(t, l)
	for id, want := range map[string][5]string{
		"episode:tt100:1:1": {"S01E01 · Pilot", "A Show", "https://web.stremio.com/#/detail/series/tt100/tt100:1:1", "https://episodes.metahub.space/tt100/1/1/w780.jpg"},
		"episode:tt100:1:2": {"S01E02 · Second", "A Show", "https://web.stremio.com/#/detail/series/tt100/tt100:1:2", "https://episodes.metahub.space/tt100/1/2/w780.jpg"},
		"episode:tt400:1:3": {"S01E03", "Midway", "https://web.stremio.com/#/detail/series/tt400/tt400:1:3", "https://episodes.metahub.space/tt400/1/3/w780.jpg"},
		"episode:tt400:1:4": {"S01E04 · Its Title", "Midway", "https://web.stremio.com/#/detail/series/tt400/tt400:1:4"},
		"series:tt100":      {"A Show", "Watched", "https://web.stremio.com/#/detail/series/tt100", "https://images.metahub.space/poster/small/tt100/img"},
		"movie:tt404":       {"Watched", "Watched", "https://web.stremio.com/#/detail/movie/tt404", "https://images.metahub.space/poster/small/tt404/img"},
		"series:tt200":      {"A Series", "Show", "https://web.stremio.com/#/detail/series/tt200", "https://images.metahub.space/poster/small/tt200/img"},
		"movie:tt300":       {"A Film", "Watching", "https://web.stremio.com/#/detail/movie/tt300", "https://images.metahub.space/poster/small/tt300/img"},
		"series:tt400":      {"Midway", "Watching", "https://web.stremio.com/#/detail/series/tt400", "https://images.metahub.space/poster/small/tt400/img", "https://web.stremio.com/#/detail/series/tt400/tt400:2:3"},
		"movie:tt401":       {"Not Added", "Watching", "https://web.stremio.com/#/detail/movie/tt401", "https://images.metahub.space/poster/small/tt401/img"},
		"movie:tmdb:1":      {"An Add-On's", "Film", "https://web.stremio.com/#/detail/movie/tmdb:1", "https://image.tmdb.org/t/p/w500/x.jpg"},
		"series:kitsu:1/?#": {"Elsewhere", "Show", "https://web.stremio.com/#/detail/series/kitsu:1%2F%3F%23"},
	} {
		if i := found[id]; [5]string{i.Title, i.Section, i.URL, i.Picture, i.Resume} != want {
			t.Errorf("%s: got %+v", id, i)
		}
	}
	if len(found) != 13 {
		t.Errorf("got %d: %+v", len(found), found)
	}
	expectQueue(t, l, "series:tt400", "movie:tt401", "movie:tt300", "series:tt200", "series:kitsu:1/?#", "movie:tmdb:1")
}

func TestOnlyAFewShowsAreAskedFor(t *testing.T) {
	l, c := apptest.WithStremio(t)
	c.Library = nil
	for n := range 60 {
		id := fmt.Sprintf("tt%d", 1000+n)
		c.Library, c.Videos[id] = append(c.Library, apptest.StremioTitle("series", id, "A Show", n)), []string{}
	}
	c.Library = append(c.Library, apptest.StremioTitle("series", "tt1", "Deleted", 0, integration.Object{"removed": true}), apptest.StremioTitle("series", "kitsu:1", "Elsewhere", 0))
	l.Shows(false)
	asked := strings.Join(c.Asked, " ") + " "
	if n := strings.Count(asked, "/meta/series/"); n != 50 || !strings.Contains(asked, "tt1000.json ") || !strings.Contains(asked, "tt1049.json ") || strings.Contains(asked, "tt1050.json ") || strings.Contains(asked, "/tt1.json ") {
		t.Errorf("asked %d times: %s", n, asked)
	}
}

func TestOnlyAWholeLibraryClearsAny(t *testing.T) {
	l, c := apptest.WithStremio(t)
	watchLog(t)
	l.Shows(false)
	before := titles(t, l)
	other := c.Library[1]
	for _, test := range []struct {
		answer string
		code   int
		failed bool
	}{
		{`{"result":[]}`, 0, true}, {`{"result":null}`, 0, true}, {`{}`, 0, true}, {`[]`, 0, true}, {"not JSON", 0, true}, {" ", 0, true}, {"hidden-key", 502, true}, {`{"result":[]}`, 403, true},
		{`{"error":{"code":99,"message":"hidden-key"}}`, 0, true}, {`{"error":"hidden-key"}`, 0, true}, {`{"result":[7,null,{}]}`, 0, true}, {`{"result":[` + other + `,"text"]}`, 0, false},
	} {
		c.Say("/api/datastoreGet", test.answer, test.code)
		l.Shows(test.failed)
		expectQueue(t, l, "movie:tt300", "series:tt200")
		if after := titles(t, l); !maps.Equal(after, before) || kept(t, l) != apptest.StremioKey {
			t.Errorf("%s: got %+v", test.answer, after)
		}
	}
	// What it says was watched leaves, even when the rest can't be read.
	c.Say("/api/datastoreGet", `{"result":[`+apptest.StremioTitle("movie", "tt300", "A Film", 0, integration.Object{"timesWatched": 1})+`,"text"]}`, 0)
	l.Shows(false)
	expectQueue(t, l, "series:tt200")
	c.Say("/api/datastoreGet", "", 0)
	l.Shows(false)
	expectQueue(t, l, "movie:tt300", "series:tt200")
	c.Library = c.Library[:2]
	l.Shows(false)
	expectQueue(t, l, "series:tt200")
	if len(titles(t, l)) != 5 {
		t.Errorf("got %+v", titles(t, l))
	}
}

func TestCinemetaFailingLeavesTheRest(t *testing.T) {
	l, c := apptest.WithStremio(t)
	watchLog(t)
	l.Shows(false)
	c.Videos["tt200"] = []string{apptest.StremioVideo("tt200", 1, "New", time.Now().Add(-time.Second))}
	for _, test := range []struct {
		answer string
		code   int
		failed bool
	}{{"", 500, true}, {"", 404, false}, {"not JSON", 0, true}, {"{}", 0, true}, {`{"meta":null}`, 0, true}, {`{"meta":{"videos":[]}}`, 0, false}} {
		c.Say("/meta/series/tt100.json", test.answer, test.code)
		l.Shows(test.failed)
		if found := titles(t, l); found["episode:tt100:1:1"].Title == "" || found["episode:tt200:1:1"].Title == "" || len(found) != 6 {
			t.Errorf("%q: got %+v", test.answer, found)
		}
	}
	// With none of them the library is still read.
	c.Say("/meta/series/tt100.json", "", 500)
	c.Say("/meta/series/tt200.json", "", 500)
	c.Library = c.Library[:2]
	l.Shows(true)
	expectQueue(t, l, "series:tt200")
	c.Say("/meta/series/tt100.json", "", 404)
	c.Say("/meta/series/tt200.json", "", 404)
	l.Shows(true)
	if len(titles(t, l)) != 6 {
		t.Errorf("got %+v", titles(t, l))
	}
}

func TestSyncKeepsWhatTheReaderDid(t *testing.T) {
	l, c := apptest.WithStremio(t)
	l.Shows(false)
	l.Do(`UPDATE items SET rating = 1, read = 1, watch = 'watched' WHERE source = 'stremio'`)
	before := titles(t, l)
	c.Videos["tt100"][0] = apptest.StremioVideo("tt100", 1, "Pilot, Again", time.Now().Add(-time.Minute))
	c.Library[1] = `{"_id":"tt200","name":null,"type":"series","poster":null,"state":null}`
	l.Shows(false)
	after := titles(t, l)
	for id, i := range after {
		if i.Rating != 1 || !i.Read || i.Watch != "watched" || i.ID != before[id].ID {
			t.Errorf("%s: got %+v", id, i)
		}
	}
	if after["episode:tt100:1:1"].Title != "S01E01 · Pilot, Again" || after["series:tt200"] != before["series:tt200"] || len(after) != 5 {
		t.Errorf("got %+v", after)
	}
	// None of it is for a model.
	liked, err := l.Store.Signalled(t.Context(), store.Liked)
	if err != nil || len(liked) != 0 {
		t.Errorf("got %+v, %v", liked, err)
	}
	l.Do(`UPDATE items SET rating = 0, read = 0, watch = '' WHERE source = 'stremio'`)
	unscored, err := l.Store.Unscored(t.Context(), time.Now().AddDate(0, 0, -30))
	if err != nil || slices.ContainsFunc(unscored, func(i store.Item) bool { return i.Source == "stremio" }) {
		t.Errorf("got %+v, %v", unscored, err)
	}
}

func TestAKeyThatNoLongerWorksIsForgotten(t *testing.T) {
	l, c := apptest.WithStremio(t)
	watchLog(t)
	l.Shows(false)
	for _, test := range []struct {
		answer string
		code   int
	}{{`{"error":{"code":1,"message":"hidden-key"}}`, 0}, {"hidden-key", 401}} {
		l.SignInToStremio()
		c.Say("/api/datastoreGet", test.answer, test.code)
		if err := l.App.Stremio.Sync(t.Context()); !errors.Is(err, stremio.ErrConnect) || strings.Contains(err.Error(), "hidden-") {
			t.Errorf("got %v", err)
		}
		if kept(t, l) != "" || len(titles(t, l)) != 5 {
			t.Errorf("kept %q and %+v", kept(t, l), titles(t, l))
		}
	}
	expectQueue(t, l, "movie:tt300", "series:tt200")

	// One signed in with since stays.
	l.SignInToStremio()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if err := l.Store.SetSetting(t.Context(), apptest.StremioSetting, "hidden-new"); err != nil {
			t.Error(err)
		}
		fmt.Fprint(w, `{"error":{"code":1}}`)
	}))
	defer server.Close()
	l.App.Stremio.API = server.URL
	l.Shows(true)
	if kept(t, l) != "hidden-new" {
		t.Errorf("kept %q", kept(t, l))
	}
}

func TestDisconnectKeepsEverythingButTheSignIn(t *testing.T) {
	l, c := apptest.WithStremio(t)
	l.Shows(false)
	before := l.Stored()
	s := l.App.Stremio
	s.Note(time.Minute, errors.New("an old failure"))
	if err := s.Disconnect(t.Context()); err != nil {
		t.Fatal(err)
	}
	if now := s.Status(); now.Failed || now.LastError != "" || !now.Next.IsZero() {
		t.Errorf("got %+v", now)
	}
	if after := l.Stored(); kept(t, l) != "" || s.Connected(t.Context()) || s.Pairing().State != "" || !maps.Equal(after, before) || after["stremio"] != 5 {
		t.Errorf("had %v, and has %v", before, after)
	}
	expectQueue(t, l, "movie:tt300", "series:tt200")
	asked := len(c.Asked)
	if err := s.Sync(t.Context()); err == nil || errors.Is(err, stremio.ErrConnect) || len(c.Asked) != asked {
		t.Errorf("got %v after asking for %q", err, c.Asked[asked:])
	}
}

func TestAnEmptyLibraryIsFineBeforeThereIsAny(t *testing.T) {
	l, c := apptest.WithStremio(t)
	c.Library = nil
	l.Shows(false)
}

func TestAShowWhoseNextEpisodeHasNoLengthIsInQueue(t *testing.T) {
	l, c := apptest.WithStremio(t)
	c.Library = []string{
		apptest.StremioTitle("series", "tt500", "On to the Next", 1, integration.Object{"timeOffset": 1, "duration": 0, "timesWatched": 4, "video_id": "tt500:1:5"}),
		apptest.StremioTitle("series", "tt501", "Not Started", 1, integration.Object{"timesWatched": 4}),
	}
	c.Videos["tt500"], c.Videos["tt501"] = []string{}, []string{}
	l.Shows(false)
	expectQueue(t, l, "series:tt500")
	if i := titles(t, l)["series:tt500"]; i.Section != "Watching" || !strings.HasSuffix(i.Resume, "/tt500:1:5") {
		t.Errorf("got %+v", i)
	}
}

func TestEpisodesAreReadLessOftenThanTheLibrary(t *testing.T) {
	l, c := apptest.WithStremio(t)
	watchLog(t)
	asked := func(when string, want ...string) {
		t.Helper()
		c.Asked = nil
		l.App.Stremio.Sync(t.Context())
		var shows []string
		for _, address := range c.Asked {
			if show, ok := strings.CutPrefix(address, "GET /meta/series/"); ok {
				shows = append(shows, strings.TrimSuffix(show, ".json"))
			}
		}
		slices.Sort(shows)
		if len(c.Asked) != len(shows)+1 || !slices.Equal(shows, want) {
			t.Errorf("%s: asked for %q", when, c.Asked)
		}
	}
	c.Say("/meta/series/tt200.json", "", 500)
	asked("at first", "tt100", "tt200")
	asked("after one failed", "tt200")
	c.Say("/meta/series/tt200.json", "", 0)
	asked("once it works", "tt200")
	asked("soon after")
	c.Library, c.Videos["tt600"] = append(c.Library, apptest.StremioTitle("series", "tt600", "Just Added", 0)), []string{}
	asked("with a new show", "tt600")
	l.App.Stremio.Pass(3 * time.Hour)
	asked("hours later", "tt100", "tt200", "tt600")
	l.App.Stremio.SyncNow()
	asked("when asked to sync", "tt100", "tt200", "tt600")
}

// field is what was watched as Stremio keeps it, by its own rules: up to the last one watched, and a bit for each.
func field(videos []string, watched ...int) string {
	bits, last := make([]byte, len(videos)/8+1), 0
	for _, n := range watched {
		bits[n/8] |= 1 << (n % 8)
		last = max(last, n)
	}
	var packed bytes.Buffer
	w := zlib.NewWriter(&packed)
	w.Write(bits)
	w.Close()
	return fmt.Sprintf("%s:%d:%s", videos[last], last+1, base64.StdEncoding.EncodeToString(packed.Bytes()))
}

func TestWatchedAmong(t *testing.T) {
	var videos []string
	for n := range 20 {
		videos = append(videos, fmt.Sprintf("tt1:1:%d", n+1))
	}
	for name, test := range map[string]struct {
		field  string
		videos []string
		want   []string
		ok     bool
	}{
		// The first two fields are Stremio's own examples.
		"stremio's":       {"tt2934286:1:5:5:eJyTZwAAAEAAIA==", []string{"tt2934286:1:1", "tt2934286:1:2", "tt2934286:1:3", "tt2934286:1:4", "tt2934286:1:5", "tt2934286:1:6"}, []string{"tt2934286:1:1", "tt2934286:1:2", "tt2934286:1:3", "tt2934286:1:4", "tt2934286:1:5"}, true},
		"no videos":       {"undefined:1:eJwDAAAAAAE=", videos, nil, false},
		"some":            {field(videos, 0, 9, 17), videos, []string{"tt1:1:1", "tt1:1:10", "tt1:1:18"}, true},
		"one came before": {field(videos, 0, 9), append([]string{"tt1:0:1"}, videos...), []string{"tt1:1:1", "tt1:1:10"}, true},
		"one went":        {field(videos, 0, 1, 9), videos[1:], []string{"tt1:1:2", "tt1:1:10"}, true},
		"none":            {field(videos), videos, nil, true},
		"last one gone":   {field(videos, 9), videos[10:], nil, false},
		"never":           {"", videos, nil, false},
		"not packed":      {"tt1:1:1:1:!", videos, nil, false},
		"not zlib":        {"tt1:1:1:1:AAAA", videos, nil, false},
		"no number":       {"tt1:1:1:x:eJyTZwAAAEAAIA==", videos, nil, false},
	} {
		if got, ok := stremio.WatchedAmong(test.field, test.videos); ok != test.ok || !slices.Equal(got, test.want) {
			t.Errorf("%s: got %q, %v", name, got, ok)
		}
	}
}

func TestWatchedEpisodesCountAsRead(t *testing.T) {
	l, c := apptest.WithStremio(t)
	now := time.Now()
	watch := func(value any) {
		c.Library[0] = apptest.StremioTitle("series", "tt100", "A Show", 1, integration.Object{"timesWatched": 3, "watched": value})
		if err := l.App.Stremio.Sync(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	expect := func(when string, first, second bool) {
		t.Helper()
		found := titles(t, l)
		if one, two := found["episode:tt100:1:1"], found["episode:tt100:1:2"]; one.Watched != first || two.Watched != second || one.Seen() != first || one.Read || two.Read {
			t.Errorf("%s: got %+v and %+v", when, one, two)
		}
		unread, err := l.Store.Unread(t.Context(), []string{"stremio"}, now.Add(-time.Hour), now.Add(time.Hour))
		if want := map[bool]int{true: 1}[!first] + map[bool]int{true: 1}[!second]; err != nil || len(unread) != want {
			t.Errorf("%s: %d are unread, %v", when, len(unread), err)
		}
	}
	// Specials are given last here, but Stremio counts them first.
	c.Videos["tt100"] = append(c.Videos["tt100"], `{"id":"tt100:0:1","season":0,"episode":1}`)
	videos := []string{"tt100:0:1", "tt100:1:1", "tt100:1:2"}
	watch(nil)
	expect("at first", false, false)
	watch(field(videos, 1))
	expect("once watched, without reading the show again", true, false)
	watch(nil)
	expect("without an answer", true, false)
	watch("unreadable")
	expect("with one that can't be read", true, false)
	watch(field(videos, 2))
	expect("once that was taken back", false, true)
	// What was read here stays so.
	l.Do(`UPDATE items SET read = 1 WHERE external_id = 'episode:tt100:1:2'`)
	watch(field(videos))
	if i := titles(t, l)["episode:tt100:1:2"]; !i.Read || i.Watched {
		t.Errorf("got %+v", i)
	}
	// With an episode that can't be read, their order isn't known.
	c.Videos["tt100"] = append(c.Videos["tt100"], `"text"`)
	l.App.Stremio.SyncNow()
	watch(field(videos, 1, 2))
	if i := titles(t, l)["episode:tt100:1:1"]; i.Watched {
		t.Errorf("got %+v", i)
	}
}

// upcoming are the names and days of what isn't out yet.
func upcoming(t *testing.T, l *apptest.Test) (found []string) {
	t.Helper()
	items, err := l.Store.StremioGroup(t.Context(), store.StremioUpcoming)
	if err != nil {
		t.Fatal(err)
	}
	for _, i := range items {
		found = append(found, i.At.Format(time.DateOnly)+" "+i.Title)
		if i.ID != 0 || !strings.HasPrefix(i.Picture, "https://images.metahub.space/poster/") {
			t.Errorf("got %+v", i)
		}
	}
	return found
}

func TestUpcoming(t *testing.T) {
	l, c := apptest.WithStremio(t)
	watchLog(t)
	now := time.Now()
	day := func(days int) string { return now.AddDate(0, 0, days).Format(time.DateOnly) }
	expect := func(when string, want ...string) {
		t.Helper()
		if got := upcoming(t, l); !slices.Equal(got, want) {
			t.Errorf("%s: got %q, want %q", when, got, want)
		}
	}
	at := func(number, days int) string {
		return apptest.StremioVideo("tt200", number, "", now.AddDate(0, 0, days))
	}
	c.Library = append(c.Library, apptest.StremioTitle("movie", "tt500", "A Coming Film", 1), apptest.StremioTitle("movie", "tt501", "Undated", 1), apptest.StremioTitle("movie", "tt502", "Out", 1))
	c.Films["tt500"], c.Films["tt502"] = day(5)+"T00:00:00.000Z", day(-5)+"T00:00:00.000Z"
	// Two on a day are in their own order.
	c.Videos["tt200"] = []string{at(10, 7), at(9, 7), at(1, 3), `{"id":"tt200:0:1","season":0,"episode":1,"released":"` + now.AddDate(0, 0, 1).UTC().Format(time.RFC3339) + `"}`, `{"id":"tt200:1:11","season":1,"episode":11}`}
	l.Shows(false)
	all := []string{day(3) + " S01E01", day(5) + " A Coming Film", day(7) + " S01E09", day(7) + " S01E10"}
	expect("at first", all...)
	expectQueue(t, l, "movie:tt300", "movie:tt502", "movie:tt501", "movie:tt500", "series:tt200")

	// Only an answer with every episode takes one away.
	for _, answer := range []string{`{}`, `{"meta":null}`, `{"meta":{"videos":[]}}`, `{"meta":{"videos":["text"]}}`, "not JSON"} {
		c.Say("/meta/series/tt200.json", answer, 0)
		c.Say("/meta/movie/tt500.json", `{"meta":{"id":"tt500"}}`, 0)
		l.App.Stremio.SyncNow()
		l.App.Stremio.Sync(t.Context())
		expect(answer, all...)
	}
	c.Say("/meta/series/tt200.json", "", 0)
	c.Say("/meta/movie/tt500.json", "", 0)
	c.Videos["tt200"] = []string{at(9, 8), at(1, 3)}
	c.Films["tt500"] = day(9) + "T00:00:00.000Z"
	l.Shows(false)
	expect("once some moved and one was called off", day(3)+" S01E01", day(8)+" S01E09", day(9)+" A Coming Film")

	// One is out as soon as its time comes, before its show is read again.
	l.Do(`UPDATE stremio_upcoming SET at = ? WHERE id = 'episode:tt200:1:1'`, now.Add(-time.Minute).Unix())
	c.Asked = nil
	if err := l.App.Stremio.Sync(t.Context()); err != nil || len(c.Asked) != 1 {
		t.Errorf("got %v after asking for %q", err, c.Asked)
	}
	expect("once one is out", day(8)+" S01E09", day(9)+" A Coming Film")
	if i := titles(t, l)["episode:tt200:1:1"]; i.Title != "S01E01" || i.Section != "A Series" || i.Read {
		t.Errorf("got %+v", i)
	}

	// One put off again leaves what counts, and comes back with what the reader did with it.
	l.Do(`UPDATE items SET read = 1 WHERE external_id = 'episode:tt200:1:1'`)
	fresh := func() int {
		t.Helper()
		items, err := l.Store.StremioGroup(t.Context(), store.StremioNew)
		if err != nil {
			t.Fatal(err)
		}
		return len(items)
	}
	l.Shows(false)
	expect("once it is put off", day(3)+" S01E01", day(8)+" S01E09", day(9)+" A Coming Film")
	if fresh() != 2 {
		t.Errorf("%d are new", fresh())
	}
	c.Videos["tt200"] = []string{at(9, 8), apptest.StremioVideo("tt200", 1, "Out", now.Add(-time.Minute))}
	l.Shows(false)
	if i := titles(t, l)["episode:tt200:1:1"]; i.Title != "S01E01 · Out" || !i.Read || fresh() != 3 {
		t.Errorf("got %+v, with %d new", i, fresh())
	}

	// What left the library isn't upcoming.
	c.Library = append(c.Library[:1], c.Library[2:]...)
	l.Shows(false)
	expect("without the show", day(9)+" A Coming Film")
}

func TestFilmsAreAskedForLittle(t *testing.T) {
	l, c := apptest.WithStremio(t)
	c.Library = []string{apptest.StremioTitle("movie", "tt300", "In Progress", 0, integration.Object{"timeOffset": 5, "duration": 10}), apptest.StremioTitle("movie", "tt301", "Watched", 0, integration.Object{"timesWatched": 1})}
	for n := range 60 {
		c.Library = append(c.Library, apptest.StremioTitle("movie", fmt.Sprintf("tt%d", 1000+n), "A Film", n))
	}
	c.Films["tt1000"], c.Films["tt1001"] = "2001-01-01T00:00:00.000Z", time.Now().AddDate(1, 0, 0).UTC().Format(time.RFC3339)
	for _, test := range []struct {
		pass time.Duration
		want int
	}{{0, 50}, {3 * time.Hour, 0}, {21 * time.Hour, 49}} { // One that is out isn't asked for again.
		c.Asked = nil
		l.App.Stremio.Pass(test.pass)
		if err := l.App.Stremio.Sync(t.Context()); err != nil {
			t.Fatal(err)
		}
		asked := strings.Join(c.Asked, " ")
		if n := strings.Count(asked, "/meta/movie/"); n != test.want || strings.Contains(asked, "tt300.") || strings.Contains(asked, "tt301.") || strings.Contains(asked, "tt1050.") {
			t.Errorf("after %v: asked %d times: %s", test.pass, n, asked)
		}
	}
}
