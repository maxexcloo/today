package apptest

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/integration"
)

const (
	// StremioEmail and StremioPassword are what the made-up account signs in with.
	StremioEmail    = "hidden-reader@example.com"
	StremioPassword = " hidden-password " // Its spaces are part of it.
	// StremioKey is the key it gives for them.
	StremioKey = "hidden-key"
	// StremioSetting is the setting the key is kept in.
	StremioSetting = "stremio-auth-key"
)

// Stremio is an account of made-up shows and films, answering as Stremio and Cinemeta do.
type Stremio struct {
	sync.Mutex
	Answers map[string]string   // What to say instead, by path.
	Codes   map[string]int      // Which status to say it with.
	Asked   []string            // Every address asked for.
	Refused []string            // What was wrong with requests.
	Library []string            // As JSON, as is the next.
	Videos  map[string][]string // By the show's ID.
	Films   map[string]string   // When each comes out, by its ID, or "" when that isn't known.
}

// Say has a path give this answer, or its own again.
func (c *Stremio) Say(path, answer string, code int) {
	c.Lock()
	defer c.Unlock()
	if delete(c.Answers, path); answer != "" || code != 0 {
		c.Answers[path] = answer
	}
	c.Codes[path] = code
}

// ServeHTTP answers as the services do.
func (c *Stremio) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.Lock()
	defer c.Unlock()
	path := r.URL.Path
	c.Asked = append(c.Asked, r.Method+" "+r.URL.String())
	content, _ := io.ReadAll(r.Body)
	if strings.Contains(fmt.Sprint(r.URL, r.Header), "hidden-") || strings.HasPrefix(path, "/meta/") && len(content) > 0 {
		c.Refused = append(c.Refused, path+": a secret is outside the body, or sent to Cinemeta")
	}
	if answer, ok := c.Answers[path]; ok {
		if c.Codes[path] != 0 {
			w.WriteHeader(c.Codes[path])
		}
		io.WriteString(w, answer)
		return
	}
	// It quotes what was sent, as it may.
	refuse := func(code int) {
		json.NewEncoder(w).Encode(integration.Object{"error": integration.Object{"code": code, "message": string(content)}})
	}
	var body struct {
		All                                        bool
		AuthKey, Collection, Email, Password, Type string
	}
	json.Unmarshal(content, &body)
	film, isFilm := strings.CutPrefix(path, "/meta/movie/")
	show, isShow := strings.CutPrefix(path, "/meta/series/")
	switch {
	case isFilm && r.Method == http.MethodGet:
		// Cinemeta answers for any, with only its ID when it has none.
		found := integration.Object{"id": strings.TrimSuffix(film, ".json"), "type": "movie"}
		if released := c.Films[strings.TrimSuffix(film, ".json")]; released != "" {
			found["released"] = released
		}
		json.NewEncoder(w).Encode(integration.Object{"meta": found})
	case isShow && r.Method == http.MethodGet:
		videos, ok := c.Videos[strings.TrimSuffix(show, ".json")]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		fmt.Fprintf(w, `{"meta":{"name":"Cinemeta's Name","videos":[%s]}}`, strings.Join(videos, ","))
	case path == "/api/login" && r.Method == http.MethodPost:
		if body.Type != "Login" || body.Email != StremioEmail || body.Password != StremioPassword {
			refuse(3)
			return
		}
		json.NewEncoder(w).Encode(integration.Object{"result": integration.Object{"authKey": StremioKey, "user": integration.Object{"email": body.Email}}})
	case path == "/api/datastoreGet" && r.Method == http.MethodPost && body.Collection == "libraryItem":
		if body.AuthKey != StremioKey {
			refuse(1)
			return
		}
		rows := ""
		if body.All {
			rows = strings.Join(c.Library, ",")
		}
		fmt.Fprintf(w, `{"result":[%s]}`, rows)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// StremioTitle is a show or film in the library, unwatched and last changed some days ago. More replaces any of its
// fields, or of its state's.
func StremioTitle(kind, id, name string, days int, more ...integration.Object) string {
	changed := time.Now().AddDate(0, 0, -days).UTC().Format("2006-01-02T15:04:05.000Z")
	state := integration.Object{"lastWatched": nil, "timeOffset": 0, "duration": 0, "timesWatched": 0, "flaggedWatched": 0, "video_id": nil, "watched": nil}
	title := integration.Object{"_id": id, "name": name, "type": kind, "poster": "https://images.metahub.space/poster/small/" + id + "/img", "removed": false, "temp": false, "_mtime": changed}
	for _, each := range more {
		for field, value := range each {
			if _, ok := state[field]; ok {
				state[field] = value
			} else {
				title[field] = value
			}
		}
	}
	title["state"] = state
	row, _ := json.Marshal(title)
	return string(row)
}

// StremioVideo is an episode of a show's first season as Cinemeta has it.
func StremioVideo(show string, number int, name string, released time.Time) string {
	row, _ := json.Marshal(integration.Object{
		"id": fmt.Sprintf("%s:1:%d", show, number), "season": 1, "episode": number, "name": name, "released": released.UTC().Format("2006-01-02T15:04:05.000Z"),
		"thumbnail": fmt.Sprintf("https://episodes.metahub.space/%s/1/%d/w780.jpg", show, number),
	})
	return string(row)
}

// WithStremio has a watched show with two episodes that just came out, a film in progress and an unwatched show,
// once it syncs. It is connected.
func WithStremio(t *testing.T) (*Test, *Stremio) {
	now := time.Now()
	c := &Stremio{
		Answers: map[string]string{}, Codes: map[string]int{}, Films: map[string]string{},
		Library: []string{
			StremioTitle("series", "tt100", "A Show", 1, integration.Object{"timesWatched": 3}),
			StremioTitle("series", "tt200", "A Series", 3),
			StremioTitle("movie", "tt300", "A Film", 9, integration.Object{"timeOffset": 60000, "duration": 6000000, "lastWatched": now.Add(-time.Hour).UTC().Format(time.RFC3339)}),
		},
		Videos: map[string][]string{
			"tt100": {StremioVideo("tt100", 1, "Pilot", now.Add(-2*time.Second)), StremioVideo("tt100", 2, "Second", now.Add(-time.Second))},
			"tt200": {},
		},
	}
	server := httptest.NewServer(c)
	t.Cleanup(func() {
		server.Close()
		if len(c.Refused) > 0 {
			t.Errorf("Stremio was asked wrongly: %q", c.Refused)
		}
	})
	l := WithLists(t)
	l.StremioAPI = server.URL
	l.Build()
	l.SignInToStremio()
	return l, c
}

// SignInToStremio keeps the key.
func (t *Test) SignInToStremio() {
	t.Helper()
	if err := t.Store.SetSetting(t.Context(), StremioSetting, StremioKey); err != nil {
		t.Fatal(err)
	}
}

// Shows reads Stremio as if all of it were due.
func (t *Test) Shows(wantError bool) {
	t.Helper()
	t.App.Stremio.SyncNow()
	if err := t.App.Stremio.Sync(t.Context()); (err != nil) != wantError {
		t.Fatalf("got %v", err)
	} else if err != nil && (strings.Contains(err.Error(), "hidden-") || strings.Contains(integration.Explain(err), "hidden-")) {
		t.Errorf("a secret is in %v", err)
	}
}
