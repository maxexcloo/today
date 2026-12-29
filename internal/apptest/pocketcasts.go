package apptest

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/maxexcloo/today/internal/integration"
)

// PocketCasts is an account of made-up shows, answering as Pocket Casts does.
type PocketCasts struct {
	sync.Mutex
	Answers  map[string]string // What to say instead, by path.
	Codes    map[string]int    // Which status to say it with.
	Episodes map[string]integration.Object
	Asked    []string // Every path asked for.
	Changes  []string // What was sent to change something.

	Fresh, Played, Started, Starred, UpNext []string
	Playlists, Shows                        []integration.Object

	Access, Refresh int    // Which token is the current one.
	Pairing         string // The error while a sign-in waits, or "" once it is approved.
}

// UUID is an ID as Pocket Casts gives them.
func UUID(n int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012d", n) }

// Say has a path give this answer, or its own again.
func (c *PocketCasts) Say(path, answer string, code int) {
	c.Lock()
	defer c.Unlock()
	if delete(c.Answers, path); answer != "" || code != 0 {
		c.Answers[path] = answer
	}
	c.Codes[path] = code
}

// Set changes a field of an episode.
func (c *PocketCasts) Set(n int, name string, value any) {
	c.Lock()
	defer c.Unlock()
	c.Episodes[UUID(n)][name] = value
}

func (c *PocketCasts) list(uuids []string) []integration.Object {
	episodes := []integration.Object{}
	for _, each := range uuids {
		episodes = append(episodes, c.Episodes[each])
	}
	return episodes
}

// ServeHTTP answers as the service does.
func (c *PocketCasts) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.Lock()
	defer c.Unlock()
	path := r.URL.Path
	c.Asked = append(c.Asked, path)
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
	if path != "/user/token" && path != "/device/authorize" && r.Header.Get("Authorization") != fmt.Sprintf("Bearer access-%d", c.Access) {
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
	switch path {
	case "/device/authorize":
		say(integration.Object{"device_code": "secret-device", "user_code": "ABCD-1234", "verification_uri": "https://pocketcasts.com/pair", "expires_in": 1800, "interval": 0})
	case "/user/token":
		if body.Device != "" {
			if c.Pairing != "" {
				w.WriteHeader(http.StatusBadRequest)
				say(integration.Object{"error": c.Pairing, "email": "reader@example.com"})
				return
			}
		} else if body.GrantType != "refresh_token" || body.RefreshToken != fmt.Sprintf("refresh-%d", c.Refresh) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		c.Access++
		c.Refresh++
		say(integration.Object{"accessToken": fmt.Sprintf("access-%d", c.Access), "refreshToken": fmt.Sprintf("refresh-%d", c.Refresh), "expiresIn": 3600})
	case "/user/new_releases":
		say(integration.Object{"episodes": c.list(c.Fresh), "total": len(c.Fresh)})
	case "/user/history":
		say(integration.Object{"episodes": c.list(c.Played)})
	case "/user/in_progress":
		say(integration.Object{"episodes": c.list(c.Started), "total": len(c.Started)})
	case "/user/starred":
		say(integration.Object{"episodes": c.list(c.Starred)})
	case "/up_next/list":
		byID := integration.Object{}
		for _, e := range c.list(c.UpNext) {
			byID[e["uuid"].(string)] = integration.Object{"podcast": e["podcastUuid"], "title": e["title"], "url": e["url"], "published": e["published"]}
		}
		say(integration.Object{"episodes": byID, "order": c.UpNext, "serverModified": 1000 + len(c.Changes)})
	case "/user/podcast/list":
		say(integration.Object{"podcasts": c.Shows})
	case "/user/playlist/list":
		say(integration.Object{"playlists": c.Playlists})
	case "/user/episode":
		if e := c.Episodes[body.UUID]; e != nil {
			say(e)
		} else {
			w.WriteHeader(http.StatusNotFound)
		}
	default:
		c.Changes = append(c.Changes, path+" "+strings.TrimSpace(string(content)))
	}
}

// PodcastToken is the setting the sign-in is kept in.
const PodcastToken = "pocketcasts-token"

// Podcasts is a Test with Pocket Casts connected.
type Podcasts struct {
	*Test
	Casts *PocketCasts
}

// WithPodcasts has two new episodes as items 3 and 4, of one show, once it syncs. Two older ones, 3 and
// 4 there, aren't held until something names them.
func WithPodcasts(t *testing.T) Podcasts {
	c := &PocketCasts{Answers: map[string]string{}, Codes: map[string]int{}, Episodes: map[string]integration.Object{}, Playlists: []integration.Object{}, Shows: []integration.Object{}, Fresh: []string{UUID(1), UUID(2)}}
	for n := 1; n <= 4; n++ {
		c.Episodes[UUID(n)] = integration.Object{
			"uuid": UUID(n), "title": fmt.Sprintf("Episode %d", n), "podcastUuid": UUID(100), "podcastTitle": "A Show",
			"published": time.Now().Add(-time.Duration(n) * time.Minute).UTC().Format(time.RFC3339), "url": fmt.Sprintf("https://audio.example/%d.mp3", n),
			"duration": 60 * 62, "playedUpTo": 0, "playingStatus": 1, "starred": false, "isDeleted": false,
		}
	}
	server := httptest.NewServer(c)
	t.Cleanup(server.Close)
	l := WithLists(t)
	l.App.PocketCasts.API = server.URL
	if err := l.Store.SetSetting(t.Context(), PodcastToken, "refresh-0"); err != nil {
		t.Fatal(err)
	}
	return Podcasts{l, c}
}

// Again syncs with everything due.
func (t Podcasts) Again(wantError bool) {
	t.Helper()
	t.App.PocketCasts.Reset()
	t.Send(wantError)
}

// Send syncs as a press does.
func (t Podcasts) Send(wantError bool) {
	t.Helper()
	if err := t.App.PocketCasts.Sync(t.Context()); (err != nil) != wantError {
		t.Fatalf("got %v", err)
	}
}

// Settle makes what was sent long enough ago for Pocket Casts to be believed over it.
func (t Podcasts) Settle() { t.Do(`UPDATE synced SET sent = 0`) }

// Changed checks what was sent to change something since it was last called.
func (t Podcasts) Changed(want ...string) {
	t.Helper()
	t.Casts.Lock()
	defer t.Casts.Unlock()
	if !slices.Equal(t.Casts.Changes, want) {
		t.Errorf("sent %q, want %q", t.Casts.Changes, want)
	}
	t.Casts.Changes = nil
}

// IsWatch checks whether an item is in Queue.
func (t Podcasts) IsWatch(id int64, want string) {
	t.Helper()
	if got := t.Item(id).Watch; got != want {
		t.Errorf("item %d is %q, want %q", id, got, want)
	}
}

// Token is the token that is kept.
func (t Podcasts) Token() string {
	t.Helper()
	token, err := t.Store.Setting(t.Context(), PodcastToken)
	if err != nil {
		t.Fatal(err)
	}
	return token
}
