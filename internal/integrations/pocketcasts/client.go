// Package pocketcasts keeps the reader's shows, Up Next, playlists and stars in step with Pocket Casts.
//
// Pocket Casts has no public API for accounts. This uses the one its own apps use, which can change
// without notice, so every field may be missing or wrong, and nothing missing clears anything here.
package pocketcasts

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
)

const (
	askEvery     = 6 * time.Hour       // How often an episode's own state is asked for.
	askFor       = 14 * 24 * time.Hour // How long after it was published, unless it is in Queue.
	askAtOnce    = 20                  // Episodes in each round.
	every        = 10 * time.Minute    // How often Up Next, playlists and what was played are read.
	longestPause = time.Hour           // After being asked to slow down.
	newEvery     = 30 * time.Minute    // How often new episodes and stars are read.
	pairFor      = 30 * time.Minute
	podcastToken = "pocketcasts-token"
	userFiles    = "da7aba5e-f11e-f11e-f11e-da7aba5ef11e" // The show of files the reader uploaded, which have no page to link to.
)

// What Pocket Casts calls each state of an episode.
const (
	statusUnplayed = 1 + iota
	statusInProgress
	statusPlayed
)

var (
	errConnect      = errors.New("Pocket Casts refused the sign-in, so connect it again")
	errDisconnected = errors.New("Pocket Casts isn't connected")
	errPaused       = errors.New("waiting, as Pocket Casts asked for fewer requests")
	errUnsendable   = errors.New("too little is known of the episode to send it")
)

var (
	errorWord   = regexp.MustCompile(`^[a-z_]{1,40}$`)
	episodeUUID = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)
)

// Service is the reader's Pocket Casts account.
type Service struct {
	*integration.Signal
	integration.Tracker

	API      string                // Where Pocket Casts' own is, which tests replace.
	Least    time.Duration         // Between asking whether a sign-in was approved.
	ListSync *integration.ListSync // Keeps the lists here and there the same.

	client *http.Client
	due    readings
	found  map[string]playlist // The playlists just read, with their episodes.
	store  *store.Store

	// The last Up Next read, as one with the same stamp but fewer episodes is only part of it.
	upNextStamp int64
	upNextSize  int

	mu      sync.Mutex // Guards the rest.
	access  string     // The access token, which is never stored.
	expires time.Time
	pairing *integration.Pairing
	pause   time.Duration // How long the last request to slow down was for.
	resume  time.Time
}

// New is one that isn't started yet.
func New(st *store.Store) *Service {
	p := &Service{
		Signal: integration.NewSignal(),
		API:    "https://api.pocketcasts.com",
		Least:  5 * time.Second,
		// A redirect could carry a token elsewhere.
		client: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, Timeout: 45 * time.Second},
		store:  st,
	}
	p.Track(integration.PocketCasts, "Pocket Casts")
	p.ListSync = &integration.ListSync{Every: every, Service: integration.PocketCasts, Shelf: p, Signal: p.Signal, Store: st}
	return p
}

// Meta describes it. It needs no setting up, only connecting.
func (p *Service) Meta() integration.Meta {
	return integration.Meta{ID: integration.PocketCasts, Name: "Pocket Casts", Section: "Media", Source: "podcast", Label: "Podcasts", Follows: "Shows", Configured: true, Connectable: true}
}

// Prompt offers to sign in.
func (p *Service) Prompt() integration.Prompt {
	return integration.Prompt{Address: "/podcasts/connect", Use: "Add the shows you follow, Up Next and your playlists.",
		Soon: "Your new episodes, Up Next and playlists will be here within a few minutes."}
}

// Routes are those of the sign-in.
func (p *Service) Routes() map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{"POST /podcasts/connect": p.connect}
}

// Connected is whether the reader has signed in.
func (p *Service) Connected(ctx context.Context) bool {
	token, err := p.store.Setting(ctx, podcastToken)
	return err == nil && token != ""
}

// Disconnect forgets the sign-in. Episodes, shows, playlists and what waits to be sent stay for the next one.
func (p *Service) Disconnect(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.store.SetSetting(ctx, podcastToken, ""); err != nil {
		return err
	}
	p.access, p.expires, p.pairing = "", time.Time{}, nil
	p.Rest()
	p.SyncNow() // Everything is read again once it is connected.
	return nil
}

// loose is a whole number that may come as text, or not at all.
type loose struct {
	Known bool
	Value int64
}

func (l *loose) UnmarshalJSON(content []byte) error {
	n, err := strconv.ParseFloat(strings.Trim(string(content), `"`), 64)
	*l = loose{err == nil && n >= 0 && n < 1<<53, int64(n)}
	if !l.Known {
		l.Value = 0
	}
	return nil
}

// post sends one request. Its errors never hold what was sent or answered, as either can have a token
// or the reader's email in it.
func (p *Service) post(ctx context.Context, path, access string, body, into any) error {
	p.mu.Lock()
	paused := time.Now().Before(p.resume)
	p.mu.Unlock()
	if paused {
		return errPaused
	}
	header := http.Header{"Accept": {"application/json"}, "User-Agent": {"today"}}
	if access != "" {
		header.Set("Authorization", "Bearer "+access)
	}
	content, err := integration.Request(ctx, p.client, http.MethodPost, p.API+path, header, body)
	var status *integration.StatusError
	if errors.As(err, &status) {
		if status.Code == http.StatusTooManyRequests {
			p.slowDown(status.Header.Get("Retry-After"))
		}
		return &integration.StatusError{Code: status.Code, Message: fmt.Sprintf("%s: %d %s %s", path, status.Code, http.StatusText(status.Code), tokenError(status.Body)), Body: status.Body}
	}
	if err != nil {
		return err
	}
	p.mu.Lock()
	p.pause = 0
	p.mu.Unlock()
	if into != nil && json.Unmarshal(content, into) != nil {
		return fmt.Errorf("%s: the answer couldn't be read", path)
	}
	return nil
}

// slowDown stops every request for as long as Pocket Casts asked, or for twice as long as last time.
func (p *Service) slowDown(after string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	seconds, _ := strconv.Atoi(after)
	p.pause = min(max(2*p.pause, time.Minute), longestPause)
	p.resume = time.Now().Add(max(p.pause, min(time.Duration(min(seconds, 1<<20))*time.Second, 24*time.Hour)))
}

// tokenError is why a sign-in was refused, such as authorization_pending, or "".
func tokenError(body []byte) string {
	var answer struct{ Error string }
	if json.Unmarshal(body, &answer) != nil || !errorWord.MatchString(answer.Error) {
		return ""
	}
	return answer.Error
}

type tokens struct {
	AccessToken, RefreshToken string
	ExpiresIn                 loose
}

// hold keeps the access token until shortly before it expires. The caller holds p.mu.
func (p *Service) hold(t tokens) {
	lasts := time.Hour
	if t.ExpiresIn.Known && t.ExpiresIn.Value > 0 {
		lasts = time.Duration(min(t.ExpiresIn.Value, 7*24*60*60)) * time.Second
	}
	p.access, p.expires = t.AccessToken, time.Now().Add(max(lasts-time.Minute, time.Minute))
}

// token is an access token other than the rejected one, asked for with the refresh token if needed.
func (p *Service) token(ctx context.Context, rejected string) (string, error) {
	p.mu.Lock()
	access := p.access
	valid := access != "" && access != rejected && time.Now().Before(p.expires)
	p.mu.Unlock()
	saved, err := p.store.Setting(ctx, podcastToken)
	if err != nil {
		return "", err
	}
	if saved == "" {
		return "", errDisconnected
	}
	if valid {
		return access, nil
	}
	var answer tokens
	err = p.post(ctx, "/user/token", "", integration.Object{"grantType": "refresh_token", "refreshToken": saved}, &answer)
	next := cmp.Or(answer.RefreshToken, saved)
	refused := integration.IsStatus(err, http.StatusBadRequest) || integration.IsStatus(err, http.StatusUnauthorized) || integration.IsStatus(err, http.StatusForbidden)
	if refused {
		log.Printf("Pocket Casts: %v", err)
		next = ""
	} else if err != nil {
		return "", err
	} else if answer.AccessToken == "" {
		return "", errors.New("/user/token: no access token in the answer")
	}
	// The reader may have signed in again or out since. The old token may no longer work, so this must be kept.
	p.mu.Lock()
	defer p.mu.Unlock()
	kept, err := p.store.SwapSetting(context.WithoutCancel(ctx), podcastToken, saved, next)
	if err != nil || !kept {
		return "", cmp.Or(err, errors.New("/user/token: the sign-in changed meanwhile"))
	}
	if refused {
		return "", errConnect
	}
	p.hold(answer)
	return p.access, nil
}

// call asks for something of the account's, again with a new access token if the first is rejected.
func (p *Service) call(ctx context.Context, path string, body, into any) error {
	access, err := p.token(ctx, "")
	if err != nil {
		return err
	}
	if err = p.post(ctx, path, access, body, into); !integration.IsStatus(err, http.StatusUnauthorized) {
		return err
	}
	if access, err = p.token(ctx, access); err != nil {
		return err
	}
	return p.post(ctx, path, access, body, into)
}

// isDown is whether Pocket Casts can't be asked anything for now.
func isDown(err error) bool {
	var unreached *url.Error
	return errors.As(err, &unreached) || errors.Is(err, errConnect) || errors.Is(err, errDisconnected) || errors.Is(err, errPaused) || integration.IsStatus(err, http.StatusTooManyRequests)
}
