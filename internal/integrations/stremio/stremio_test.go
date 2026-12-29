package stremio_test

import (
	"bytes"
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
	if len(found) != 10 {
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
	if len(titles(t, l)) != 4 {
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
		if found := titles(t, l); found["episode:tt100:1:1"].Title == "" || found["episode:tt200:1:1"].Title == "" || len(found) != 5 {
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
	if len(titles(t, l)) != 5 {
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
	if after["episode:tt100:1:1"].Title != "S01E01 · Pilot, Again" || after["series:tt200"] != before["series:tt200"] || len(after) != 4 {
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
		if kept(t, l) != "" || len(titles(t, l)) != 4 {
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
	if after := l.Stored(); kept(t, l) != "" || s.Connected(t.Context()) || s.Pairing().State != "" || !maps.Equal(after, before) || after["stremio"] != 4 {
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
