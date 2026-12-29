package apptest

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/config"
	"github.com/maxexcloo/today/internal/integration"
)

const (
	// TraktSecret is the made-up Trakt app's secret.
	TraktSecret = "hidden-trakt"
	// TraktToken is the setting the sign-in is kept in.
	TraktToken = "trakt-token"
)

// Trakt is an account of made-up shows and films, answering as Trakt does.
type Trakt struct {
	sync.Mutex
	Answers  map[string]string // What to say instead, by path.
	Codes    map[string]int    // Which status to say it with.
	Asked    []string          // Every address asked for.
	Refused  []string          // What was wrong with requests.
	Episodes []string          // As JSON, as are the next.
	Shows    []string
	Movies   []string

	Turn    int // Which token is the current one.
	Pairing int // The status while a sign-in waits, or 0 once it is approved.
}

// Say has a path give this answer, or its own again.
func (c *Trakt) Say(path, answer string, code int) {
	c.Lock()
	defer c.Unlock()
	if delete(c.Answers, path); answer != "" || code != 0 {
		c.Answers[path] = answer
	}
	c.Codes[path] = code
}

// ServeHTTP answers as the service does.
func (c *Trakt) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.Lock()
	defer c.Unlock()
	path := r.URL.Path
	c.Asked = append(c.Asked, r.Method+" "+r.URL.String())
	for name, want := range map[string]string{"trakt-api-version": "2", "trakt-api-key": "client", "User-Agent": "today"} {
		if got := r.Header.Get(name); got != want {
			c.Refused = append(c.Refused, fmt.Sprintf("%s: %s is %q", path, name, got))
		}
	}
	content, _ := io.ReadAll(r.Body)
	var body struct {
		Client  string `json:"client_id"`
		Secret  string `json:"client_secret"`
		Grant   string `json:"grant_type"`
		Refresh string `json:"refresh_token"`
		Code    string
	}
	json.Unmarshal(content, &body)
	signingIn := strings.HasPrefix(path, "/oauth/")
	if signingIn && (r.Method != http.MethodPost || body.Client != "client" || path != "/oauth/device/code" && body.Secret != TraktSecret) {
		c.Refused = append(c.Refused, path+": not from the app")
	}
	if !signingIn && (r.Method != http.MethodGet || r.Header.Get("Authorization") != fmt.Sprintf("Bearer hidden-access-%d", c.Turn)) {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if answer, ok := c.Answers[path]; ok {
		if c.Codes[path] != 0 {
			w.WriteHeader(c.Codes[path])
		}
		io.WriteString(w, answer)
		return
	}
	say := func(answer any) { json.NewEncoder(w).Encode(answer) }
	next := func() {
		c.Turn++
		say(integration.Object{"access_token": fmt.Sprintf("hidden-access-%d", c.Turn), "refresh_token": fmt.Sprintf("hidden-refresh-%d", c.Turn), "expires_in": 86400, "created_at": time.Now().Unix()})
	}
	list := func(rows []string) { io.WriteString(w, "["+strings.Join(rows, ",")+"]") }
	paged := func(rows []string) {
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		from := min((page-1)*limit, len(rows))
		list(rows[from:min(from+limit, len(rows))])
	}
	switch {
	case path == "/oauth/device/code":
		say(integration.Object{"device_code": "hidden-device", "user_code": "ABCD1234", "verification_url": "https://trakt.tv/activate", "expires_in": 600, "interval": 0})
	case path == "/oauth/device/token" && body.Code == "hidden-device":
		if c.Pairing != 0 {
			w.WriteHeader(c.Pairing)
			io.WriteString(w, string(content)) // It may quote anything.
			return
		}
		next()
	case path == "/oauth/token":
		if body.Grant != "refresh_token" || body.Refresh != fmt.Sprintf("hidden-refresh-%d", c.Turn) {
			w.WriteHeader(http.StatusUnauthorized)
			io.WriteString(w, string(content))
			return
		}
		next()
	case strings.HasPrefix(path, "/calendars/my/shows/"):
		list(c.Episodes)
	case path == "/sync/watchlist/shows":
		paged(c.Shows)
	case path == "/sync/watchlist/movies":
		paged(c.Movies)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// TraktEpisode is an episode in the calendar, of a show with an ID at IMDb or none.
func TraktEpisode(id int, title, imdb string, aired time.Time) string {
	row, _ := json.Marshal(integration.Object{
		"first_aired": aired.UTC().Format("2006-01-02T15:04:05.000Z"),
		"episode":     integration.Object{"season": 1, "number": id, "title": title, "ids": integration.Object{"trakt": id, "imdb": nil}},
		"show":        integration.Object{"title": "A Show", "ids": integration.Object{"trakt": 456, "imdb": imdb, "slug": "a-show"}},
	})
	return string(row)
}

// TraktTitle is a show or movie on the watchlist, added some days ago.
func TraktTitle(kind string, id int, title, imdb string, days int) string {
	row, _ := json.Marshal(integration.Object{
		"listed_at": time.Now().AddDate(0, 0, -days).UTC().Format(time.RFC3339), "type": kind,
		kind: integration.Object{"title": title, "year": 2026, "ids": integration.Object{"trakt": id, "imdb": imdb, "slug": fmt.Sprintf("%s-%d", kind, id)}},
	})
	return string(row)
}

// WithTrakt has two episodes that just aired, and a show and a film on the watchlist, once it syncs. It is
// connected.
func WithTrakt(t *testing.T) (*Test, *Trakt) {
	now := time.Now()
	c := &Trakt{
		Answers: map[string]string{}, Codes: map[string]int{},
		Episodes: []string{TraktEpisode(1, "Pilot", "tt100", now.Add(-2*time.Second)), TraktEpisode(2, "Second", "tt100", now.Add(-time.Second))},
		Shows:    []string{TraktTitle("show", 7, "A Series", "tt200", 3)},
		Movies:   []string{TraktTitle("movie", 7, "A Film", "tt300", 0)},
	}
	server := httptest.NewServer(c)
	t.Cleanup(func() {
		server.Close()
		if len(c.Refused) > 0 {
			t.Errorf("Trakt was asked wrongly: %q", c.Refused)
		}
	})
	l := WithLists(t)
	l.Config.Trakt = config.Trakt{ID: "client", Secret: TraktSecret}
	l.TraktAPI = server.URL
	l.Build()
	l.SignInToTrakt()
	return l, c
}

// SignInToTrakt keeps the first token, which works for another day.
func (t *Test) SignInToTrakt() {
	t.Helper()
	kept := fmt.Sprintf(`{"access_token":"hidden-access-0","refresh_token":"hidden-refresh-0","expires_in":86400,"created_at":%d}`, time.Now().Unix())
	if err := t.Store.SetSetting(t.Context(), TraktToken, kept); err != nil {
		t.Fatal(err)
	}
}

// Shows reads Trakt.
func (t *Test) Shows(wantError bool) {
	t.Helper()
	if err := t.App.Trakt.Sync(t.Context()); (err != nil) != wantError {
		t.Fatalf("got %v", err)
	} else if err != nil && (strings.Contains(err.Error(), "hidden-") || strings.Contains(integration.Explain(err), "hidden-")) {
		t.Errorf("a secret is in %v", err)
	}
}
