package trakt_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/apptest"
	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/integrations/trakt"
	"github.com/maxexcloo/today/internal/store"
)

// captured is a log that a sign-in's own goroutine can write to while it is read.
type captured struct {
	sync.Mutex
	bytes.Buffer
}

func (c *captured) Write(p []byte) (int, error) {
	c.Lock()
	defer c.Unlock()
	return c.Buffer.Write(p)
}

func (c *captured) String() string {
	c.Lock()
	defer c.Unlock()
	return c.Buffer.String()
}

// watchLog checks at the end that nothing logged has a secret.
func watchLog(t *testing.T) {
	logged := &captured{}
	log.SetOutput(logged)
	t.Cleanup(func() {
		log.SetOutput(os.Stderr)
		if text := logged.String(); strings.Contains(text, "hidden-") || strings.Contains(text, "ABCD1234") {
			t.Errorf("logged %s", text)
		}
	})
}

// kept is the sign-in that is stored.
func kept(t *testing.T, l *apptest.Test) (found struct {
	Access  string `json:"access_token"`
	Refresh string `json:"refresh_token"`
	Created int64  `json:"created_at"`
}) {
	t.Helper()
	saved, err := l.Store.Setting(t.Context(), apptest.TraktToken)
	if err == nil && saved != "" {
		err = json.Unmarshal([]byte(saved), &found)
	}
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// titles are what is stored from Trakt, by the ID it is stored under.
func titles(t *testing.T, l *apptest.Test) map[string]store.Item {
	t.Helper()
	items, err := l.Items(t.Context(), "source = 'trakt'")
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]store.Item{}
	for _, i := range items {
		found[i.ExternalID] = i
	}
	return found
}

func expectWatchlist(t *testing.T, l *apptest.Test, want ...string) {
	t.Helper()
	items, err := l.Store.Watchlist(t.Context())
	var got []string
	for _, i := range items {
		got = append(got, i.ExternalID)
	}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("the watchlist has %q, %v, want %q", got, err, want)
	}
}

// settle waits until the sign-in ends.
func settle(l *apptest.Test) string {
	for range 200 {
		if l.App.Trakt.Pairing().State != "waiting" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	return l.App.Trakt.Pairing().State
}

func TestSignIn(t *testing.T) {
	for _, test := range []struct {
		code         int
		state, shows string
	}{
		{0, "connected", "Trakt Is Connected"},
		{http.StatusTeapot, "refused", "The Sign-In Was Refused"},
		{http.StatusGone, "expired", "The Code Expired"},
		{http.StatusConflict, "expired", "The Code Expired"},
		{http.StatusNotFound, "expired", "The Code Expired"},
		{http.StatusForbidden, "failed", "Trakt Didn&#39;t Connect"},
	} {
		t.Run(fmt.Sprint(test.code), func(t *testing.T) {
			l, c := apptest.WithTrakt(t)
			watchLog(t)
			l.Do(`DELETE FROM settings WHERE name = '` + apptest.TraktToken + `'`)
			l.App.Trakt.Least = 10 * time.Millisecond
			c.Pairing = http.StatusBadRequest
			if code := l.Post("/trakt/connect", nil); code != http.StatusSeeOther {
				t.Fatalf("got %d", code)
			}
			page := l.Page("/trakt/connect")
			for _, want := range []string{"ABCD1234", `href="https://trakt.tv/activate"`, "Open Trakt", "data-waiting", "data-copy hidden"} {
				if !strings.Contains(page, want) {
					t.Errorf("no %s in %s", want, page)
				}
			}
			l.Post("/trakt/connect", nil) // Pressing it again keeps the code already shown.
			// It goes on asking while it waits, is slowed down or can't be answered.
			for _, code := range []int{http.StatusTooManyRequests, http.StatusBadGateway} {
				c.Lock()
				c.Pairing = code
				c.Unlock()
				time.Sleep(30 * time.Millisecond)
				if state := l.App.Trakt.Pairing().State; state != "waiting" {
					t.Fatalf("%d: got %q", code, state)
				}
			}
			c.Lock()
			if n := strings.Count(strings.Join(c.Asked, " "), "/oauth/device/code"); n != 1 {
				t.Errorf("asked for %d codes", n)
			}
			c.Pairing = test.code
			c.Unlock()
			state, page := settle(l), l.Page("/trakt/connect")
			if state != test.state || !strings.Contains(strings.ReplaceAll(page, "'", "&#39;"), test.shows) || strings.Contains(page, "ABCD") || strings.Contains(page, "hidden-") || strings.Contains(page, "data-waiting") || strings.Contains(page, "Try Again") != (state != "connected") {
				t.Errorf("got %q and %s", state, page)
			}
			if want := map[bool]string{true: "hidden-refresh-1"}[state == "connected"]; kept(t, l).Refresh != want {
				t.Errorf("kept %+v", kept(t, l))
			}
			if state == "connected" {
				if !l.App.Trakt.Everything() || !strings.Contains(page, `href="/tv">Go to TV &amp; Film<`) || !strings.Contains(page, "Your new episodes and watchlist will be here") {
					t.Errorf("got %s", page)
				}
				l.Shows(false)
			}
		})
	}
}

func TestSlowingDownAsksLessOften(t *testing.T) {
	l, c := apptest.WithTrakt(t)
	l.App.Trakt.Least = 10 * time.Millisecond
	c.Pairing = http.StatusTooManyRequests
	l.Post("/trakt/connect", nil)
	time.Sleep(200 * time.Millisecond)
	c.Lock()
	defer c.Unlock()
	if n := strings.Count(strings.Join(c.Asked, " "), "/oauth/device/token"); n < 1 || n > 5 { // It would be about 20.
		t.Errorf("asked %d times", n)
	}
	c.Pairing = http.StatusGone
}

func TestSignInEndsWithItsCode(t *testing.T) {
	l, c := apptest.WithTrakt(t)
	l.App.Trakt.Least = 10 * time.Millisecond
	l.Do(`DELETE FROM settings WHERE name = '` + apptest.TraktToken + `'`)
	c.Pairing = http.StatusBadRequest
	c.Say("/oauth/device/code", `{"device_code":"hidden-device","user_code":"C","verification_url":"https://trakt.tv/activate","expires_in":1}`, 0)
	l.Post("/trakt/connect", nil)
	if state := settle(l); state != "expired" {
		t.Errorf("got %q", state)
	}
}

func TestSignInOnlyLinksToTrakt(t *testing.T) {
	l, c := apptest.WithTrakt(t)
	watchLog(t)
	l.Do(`DELETE FROM settings WHERE name = '` + apptest.TraktToken + `'`)
	for _, link := range []string{"", "http://trakt.tv/activate", "https://trakt.tv.example/activate", "https://trakt.tv@example.com/", "https://user@trakt.tv/activate", "https://example.com/trakt.tv", "javascript:alert(1)"} {
		c.Say("/oauth/device/code", `{"device_code":"hidden-device","user_code":"C","verification_url":"`+link+`"}`, 0)
		l.Post("/trakt/connect", nil)
		if page := l.Page("/trakt/connect"); l.App.Trakt.Pairing().State != "failed" || link != "" && strings.Contains(page, link) {
			t.Errorf("%s: got %s", link, page)
		}
	}
	for _, answer := range []string{`{}`, `[]`, `not JSON`, `{"device_code":7}`} {
		c.Say("/oauth/device/code", answer, 0)
		l.Post("/trakt/connect", nil)
		if state := l.App.Trakt.Pairing().State; state != "failed" {
			t.Errorf("%s: got %q", answer, state)
		}
	}
}

func TestTokenIsReplacedOnce(t *testing.T) {
	l, c := apptest.WithTrakt(t)
	watchLog(t)
	refreshes := func() int { return strings.Count(strings.Join(c.Asked, " "), "/oauth/token") }
	l.Shows(false)
	if refreshes() != 0 {
		t.Errorf("asked for %q", c.Asked)
	}
	// One about to expire is replaced first, and the new one is used from then on.
	l.Do(`UPDATE settings SET value = json_set(value, '$.created_at', unixepoch() - 86390) WHERE name = '` + apptest.TraktToken + `'`)
	l.Shows(false)
	l.Shows(false)
	if now := kept(t, l); refreshes() != 1 || now.Access != "hidden-access-1" || now.Refresh != "hidden-refresh-1" || now.Created == 0 {
		t.Errorf("kept %+v after %d", now, refreshes())
	}
	// So is one refused early, and what was asked is asked again.
	l.Do(`UPDATE settings SET value = json_set(value, '$.access_token', 'hidden-old') WHERE name = '` + apptest.TraktToken + `'`)
	l.Shows(false)
	if now := kept(t, l); refreshes() != 2 || now.Refresh != "hidden-refresh-2" {
		t.Errorf("kept %+v after %d", now, refreshes())
	}

	// The reader needn't connect again when it only can't be reached.
	l.Do(`UPDATE settings SET value = json_set(value, '$.created_at', 1) WHERE name = '` + apptest.TraktToken + `'`)
	for _, code := range []int{http.StatusBadGateway, http.StatusTooManyRequests, http.StatusOK} {
		c.Say("/oauth/token", `{}`, code)
		l.Shows(true)
	}
	if now := kept(t, l); now.Refresh != "hidden-refresh-2" {
		t.Errorf("kept %+v", now)
	}
	// But must when it is refused, which leaves everything here.
	for _, code := range []int{http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden} {
		l.SignInToTrakt()
		l.Do(`UPDATE settings SET value = json_set(value, '$.created_at', 1) WHERE name = '` + apptest.TraktToken + `'`)
		c.Say("/oauth/token", `{"error":"hidden-refresh-0"}`, code)
		if err := l.App.Trakt.Sync(t.Context()); !errors.Is(err, trakt.ErrConnect) || strings.Contains(err.Error(), "hidden-") {
			t.Errorf("%d: got %v", code, err)
		}
		if l.App.Trakt.Connected(t.Context()) || len(titles(t, l)) != 4 {
			t.Errorf("%d: kept %+v", code, kept(t, l))
		}
	}
	if page := l.Page("/tv"); !strings.Contains(page, "Connect Trakt") || !strings.Contains(page, "S01E02 · Second") {
		t.Errorf("got %s", page)
	}
}

func TestSigningOutWhileATokenIsReplaced(t *testing.T) {
	l, _ := apptest.WithTrakt(t)
	l.Do(`UPDATE settings SET value = json_set(value, '$.created_at', 1) WHERE name = '` + apptest.TraktToken + `'`)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if err := l.App.Trakt.Disconnect(t.Context()); err != nil {
			t.Error(err)
		}
		fmt.Fprint(w, `{"access_token":"hidden-access-1","refresh_token":"hidden-refresh-1"}`)
	}))
	defer server.Close()
	l.App.Trakt.API = server.URL
	l.Shows(true)
	if now := kept(t, l); now.Refresh != "" {
		t.Errorf("kept %+v", now)
	}
}

func TestRedirectsAreNotFollowed(t *testing.T) {
	l, _ := apptest.WithTrakt(t)
	followed := false
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { followed = true }))
	defer elsewhere.Close()
	server := httptest.NewServer(http.RedirectHandler(elsewhere.URL, http.StatusTemporaryRedirect))
	defer server.Close()
	l.App.Trakt.API = server.URL
	l.Shows(true)
	l.Post("/trakt/connect", nil)
	if followed || l.App.Trakt.Pairing().State != "failed" {
		t.Error("a redirect was followed")
	}
}

func TestSync(t *testing.T) {
	l, c := apptest.WithTrakt(t)
	c.Episodes = append(c.Episodes, apptest.TraktEpisode(3, "Later Today", "tt100", time.Now().Add(time.Hour)), apptest.TraktEpisode(4, "", "", time.Now().Add(-time.Minute)))
	l.Shows(false)
	c.Lock()
	if want := "GET /calendars/my/shows/" + time.Now().UTC().AddDate(0, 0, -14).Format(time.DateOnly) + "/15"; c.Asked[0] != want {
		t.Errorf("asked for %q, want %q", c.Asked[0], want)
	}
	c.Unlock()
	found := titles(t, l)
	for id, want := range map[string][3]string{
		"ep:1":    {"S01E01 · Pilot", "A Show", "https://web.stremio.com/#/detail/series/tt100/tt100:1:1"},
		"ep:2":    {"S01E02 · Second", "A Show", "https://web.stremio.com/#/detail/series/tt100/tt100:1:2"},
		"ep:4":    {"S01E04", "A Show", "https://trakt.tv/shows/a-show/seasons/1/episodes/4"},
		"show:7":  {"A Series (2026)", "Show", "https://web.stremio.com/#/detail/series/tt200"},
		"movie:7": {"A Film (2026)", "Film", "https://web.stremio.com/#/detail/movie/tt300"},
	} {
		if i := found[id]; [3]string{i.Title, i.Section, i.URL} != want {
			t.Errorf("%s: got %+v", id, i)
		}
	}
	if len(found) != 5 {
		t.Errorf("got %+v", found)
	}
	expectWatchlist(t, l, "movie:7", "show:7")
}

func TestAddressesWithoutAnIDAtIMDb(t *testing.T) {
	l, c := apptest.WithTrakt(t)
	c.Episodes = nil
	for _, imdb := range []string{"", "nm1", "tt1/../x", "tt", " tt1"} {
		c.Shows, c.Movies = []string{apptest.TraktTitle("show", 7, "A Series", imdb, 1)}, []string{apptest.TraktTitle("movie", 7, "A Film", imdb, 1)}
		l.Shows(false)
		found := titles(t, l)
		if show, movie := found["show:7"].URL, found["movie:7"].URL; show != "https://trakt.tv/shows/show-7" || movie != "https://trakt.tv/movies/movie-7" {
			t.Errorf("%q: got %s and %s", imdb, show, movie)
		}
	}
	// It opens in Stremio once the ID is known, and still does when that is missing from a later answer.
	for _, imdb := range []string{"tt5", ""} {
		c.Movies = []string{apptest.TraktTitle("movie", 7, "A Film", imdb, 1)}
		l.Shows(false)
		if got := titles(t, l)["movie:7"].URL; got != "https://web.stremio.com/#/detail/movie/tt5" {
			t.Errorf("%q: got %s", imdb, got)
		}
	}
	// A page's name can't lead elsewhere, and without one its ID will do.
	c.Movies = []string{`{"movie":{"title":"One","ids":{"trakt":1,"slug":"../a?b#c"}}}`, `{"movie":{"title":"Two","ids":{"trakt":2}}}`}
	l.Shows(false)
	if found := titles(t, l); found["movie:1"].URL != "https://trakt.tv/movies/..%2Fa%3Fb%23c" || found["movie:2"].URL != "https://trakt.tv/movies/2" {
		t.Errorf("got %+v", found)
	}
}

func TestOnlyAWholeWatchlistClearsAny(t *testing.T) {
	l, c := apptest.WithTrakt(t)
	other := apptest.TraktTitle("show", 8, "Another", "tt8", 1)
	c.Shows = append(c.Shows, other)
	l.Shows(false)
	expectWatchlist(t, l, "movie:7", "show:8", "show:7")
	const path = "/sync/watchlist/shows"
	for _, test := range []struct {
		answer string
		code   int
		failed bool
	}{
		{"[]", 0, false}, {"null", 0, true}, {"{}", 0, true}, {"not JSON", 0, true}, {" ", 0, true}, {`{"error":"hidden-access-0"}`, 502, true}, {"[]", 401, true},
		{"[7,null,{}]", 0, true}, {"[" + other + `,{"show":{"title":"No ID"}}]`, 0, false}, {"[" + other + `,"text"]`, 0, false},
	} {
		c.Say(path, test.answer, test.code)
		l.Shows(test.failed)
		expectWatchlist(t, l, "movie:7", "show:8", "show:7")
		l.SignInToTrakt()
		c.Turn = 0
	}
	c.Say(path, "", 0)
	c.Say("/calendars/my/shows/"+time.Now().UTC().AddDate(0, 0, -14).Format(time.DateOnly)+"/15", "", 500) // Which doesn't stop the rest.
	c.Shows = []string{other}
	l.Shows(true)
	expectWatchlist(t, l, "movie:7", "show:8")
	if len(titles(t, l)) != 5 {
		t.Errorf("got %+v", titles(t, l))
	}
	c.Shows = append(c.Shows, apptest.TraktTitle("show", 7, "A Series", "tt200", 0)) // Added again.
	c.Movies = nil
	l.Do(`UPDATE items SET at = at - 60 WHERE external_id = 'movie:7'`)
	l.Shows(true)
	expectWatchlist(t, l, "show:7", "movie:7", "show:8")
}

func TestLongWatchlistIsReadWhole(t *testing.T) {
	l, c := apptest.WithTrakt(t)
	c.Movies = nil
	for n := range 250 {
		c.Movies = append(c.Movies, apptest.TraktTitle("movie", n+1, "A Film", fmt.Sprintf("tt%d", n+1), 1))
	}
	count := func(want int) {
		t.Helper()
		if n := l.Count(`SELECT COUNT(*) FROM trakt WHERE kind = 'movie' AND watchlist = 1`); n != want {
			t.Errorf("%d films, want %d", n, want)
		}
	}
	l.Shows(false)
	count(250)
	// A Trakt that gives everything at once, whatever page is asked for, is fine too.
	c.Say("/sync/watchlist/movies", "["+strings.Join(c.Movies[:240], ",")+"]", 0)
	l.Shows(false)
	count(240)
}

func TestSyncKeepsWhatTheReaderDid(t *testing.T) {
	l, c := apptest.WithTrakt(t)
	l.Shows(false)
	l.Do(`UPDATE items SET rating = 1, read = 1, watch = 'watched' WHERE source = 'trakt'`)
	c.Episodes[0] = apptest.TraktEpisode(1, "Pilot, Again", "tt100", time.Now().Add(-time.Minute))
	c.Movies[0] = `{"movie":{"title":null,"ids":{"trakt":7,"imdb":"tt300"}}}`
	before := titles(t, l)
	l.Shows(false)
	after := titles(t, l)
	for id, i := range after {
		if i.Rating != 1 || !i.Read || i.Watch != "watched" || i.ID != before[id].ID {
			t.Errorf("%s: got %+v", id, i)
		}
	}
	if after["ep:1"].Title != "S01E01 · Pilot, Again" || after["movie:7"] != before["movie:7"] || len(after) != 4 {
		t.Errorf("got %+v", after)
	}
	// None of it is for a model.
	liked, err := l.Store.Signalled(t.Context(), store.Liked)
	if err != nil || len(liked) != 0 {
		t.Errorf("got %+v, %v", liked, err)
	}
	l.Do(`UPDATE items SET rating = 0, read = 0, watch = '' WHERE source = 'trakt'`)
	unscored, err := l.Store.Unscored(t.Context(), time.Now().AddDate(0, 0, -30))
	if err != nil || slices.ContainsFunc(unscored, func(i store.Item) bool { return i.Source == "trakt" }) {
		t.Errorf("got %+v, %v", unscored, err)
	}
}

func TestDisconnectKeepsEverythingButTheSignIn(t *testing.T) {
	l, c := apptest.WithTrakt(t)
	l.Shows(false)
	before := l.Stored()
	s := l.App.Trakt
	s.Note(time.Minute, errors.New("an old failure"))
	if err := s.Disconnect(t.Context()); err != nil {
		t.Fatal(err)
	}
	if now := s.Status(); now.Failed || now.LastError != "" || !now.Next.IsZero() {
		t.Errorf("got %+v", now)
	}
	if after := l.Stored(); kept(t, l).Refresh != "" || s.Connected(t.Context()) || s.Pairing().State != "" || !maps.Equal(after, before) || after["trakt"] != 4 {
		t.Errorf("had %v, and has %v", before, after)
	}
	expectWatchlist(t, l, "movie:7", "show:7")
	asked := len(c.Asked)
	if err := s.Sync(t.Context()); err == nil || errors.Is(err, trakt.ErrConnect) || len(c.Asked) != asked {
		t.Errorf("got %v after asking for %q", err, c.Asked[asked:])
	}
}

func TestErrorsHoldNoSecrets(t *testing.T) {
	l, c := apptest.WithTrakt(t)
	watchLog(t)
	c.Say("/sync/watchlist/movies", `hidden-access-0 hidden-refresh-0 `+apptest.TraktSecret, http.StatusInternalServerError)
	l.Shows(true) // Which checks the error too.
	err := l.App.Trakt.Sync(t.Context())
	if got := integration.Explain(err); got != "answered 500 Internal Server Error" {
		t.Errorf("got %q", got)
	}
}
