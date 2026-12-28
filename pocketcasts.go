package main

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
)

// Pocket Casts has no public API for accounts. This uses the one its own apps use, which can change
// without notice, so every field may be missing or wrong, and nothing missing clears anything here.

const (
	askEvery     = 6 * time.Hour       // How often an episode's own state is asked for.
	askFor       = 14 * 24 * time.Hour // How long after it was published, unless it is in Queue.
	askAtOnce    = 20                  // Episodes in each round.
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

var pocketCastsAPI = "https://api.pocketcasts.com"

var (
	errConnect    = errors.New("Pocket Casts refused the sign-in, so connect it again")
	errPaused     = errors.New("waiting, as Pocket Casts asked for fewer requests")
	errUnsendable = errors.New("too little is known of the episode to send it")
)

var (
	errorWord   = regexp.MustCompile(`^[a-z_]{1,40}$`)
	episodeUUID = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)
)

type pocketCasts struct {
	client *http.Client
	kick   chan struct{}
	least  time.Duration // Between asking whether a sign-in was approved.
	store  *store

	// The last Up Next read, as one with the same stamp but fewer episodes is only part of it.
	upNextStamp int64
	upNextSize  int

	mu      sync.Mutex // Guards the rest.
	access  string     // The access token, which is never stored.
	expires time.Time
	pairing *pairing
	pause   time.Duration // How long the last request to slow down was for.
	resume  time.Time
}

// pairing is a sign-in, from asking for a code until it is approved or ends.
type pairing struct {
	State      string // waiting, connected, expired, refused or failed
	Code, Link string
	Until      time.Time
}

func newPocketCasts(s *store) *pocketCasts {
	return &pocketCasts{
		// A redirect could carry a token elsewhere.
		client: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, Timeout: 45 * time.Second},
		kick:   make(chan struct{}, 1),
		least:  5 * time.Second,
		store:  s,
	}
}

// sync asks for a sync soon; one already waiting covers it.
func (p *pocketCasts) sync() {
	select {
	case p.kick <- struct{}{}:
	default:
	}
}

func (p *pocketCasts) connected(ctx context.Context) bool {
	if p == nil {
		return false
	}
	token, err := p.store.setting(ctx, podcastToken)
	return err == nil && token != ""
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
func (p *pocketCasts) post(ctx context.Context, path, access string, body, into any) error {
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
	content, err := request(ctx, p.client, http.MethodPost, pocketCastsAPI+path, header, body)
	var status *statusError
	if errors.As(err, &status) {
		if status.code == http.StatusTooManyRequests {
			p.slowDown(status.header.Get("Retry-After"))
		}
		return &statusError{code: status.code, message: fmt.Sprintf("%s: %d %s %s", path, status.code, http.StatusText(status.code), tokenError(status.body)), body: status.body}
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
func (p *pocketCasts) slowDown(after string) {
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
func (p *pocketCasts) hold(t tokens) {
	lasts := time.Hour
	if t.ExpiresIn.Known && t.ExpiresIn.Value > 0 {
		lasts = time.Duration(min(t.ExpiresIn.Value, 7*24*60*60)) * time.Second
	}
	p.access, p.expires = t.AccessToken, time.Now().Add(max(lasts-time.Minute, time.Minute))
}

// token is an access token other than the rejected one, asked for with the refresh token if needed.
func (p *pocketCasts) token(ctx context.Context, rejected string) (string, error) {
	p.mu.Lock()
	access := p.access
	valid := access != "" && access != rejected && time.Now().Before(p.expires)
	p.mu.Unlock()
	saved, err := p.store.setting(ctx, podcastToken)
	if err != nil {
		return "", err
	}
	if saved == "" {
		return "", errConnect
	}
	if valid {
		return access, nil
	}
	var answer tokens
	err = p.post(ctx, "/user/token", "", object{"grantType": "refresh_token", "refreshToken": saved}, &answer)
	next := cmp.Or(answer.RefreshToken, saved)
	refused := isStatus(err, http.StatusBadRequest) || isStatus(err, http.StatusUnauthorized) || isStatus(err, http.StatusForbidden)
	if refused {
		log.Printf("Pocket Casts: %v", err)
		next = ""
	} else if err != nil {
		return "", err
	} else if answer.AccessToken == "" {
		return "", errors.New("/user/token: no access token in the answer")
	}
	// The reader may have signed in again since. The old token may no longer work, so this must be kept.
	kept, err := p.store.db.ExecContext(context.WithoutCancel(ctx), `UPDATE settings SET value = ? WHERE name = ? AND value = ?`, next, podcastToken, saved)
	if err != nil {
		return "", err
	}
	if n, err := kept.RowsAffected(); err != nil || n == 0 {
		return "", cmp.Or(err, errors.New("/user/token: the sign-in changed meanwhile"))
	}
	if refused {
		return "", errConnect
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.hold(answer)
	return p.access, nil
}

// call asks for something of the account's, again with a new access token if the first is rejected.
func (p *pocketCasts) call(ctx context.Context, path string, body, into any) error {
	access, err := p.token(ctx, "")
	if err != nil {
		return err
	}
	if err = p.post(ctx, path, access, body, into); !isStatus(err, http.StatusUnauthorized) {
		return err
	}
	if access, err = p.token(ctx, access); err != nil {
		return err
	}
	return p.post(ctx, path, access, body, into)
}

// isPairAddress is whether an address to approve a sign-in at is Pocket Casts' own.
func isPairAddress(address string) bool {
	link, err := url.Parse(address)
	return err == nil && link.Scheme == "https" && link.Host == "pocketcasts.com" && link.User == nil
}

// connect asks for a code and waits for its approval, which the page it goes to shows.
func (p *pocketCasts) connect(w http.ResponseWriter, r *http.Request) {
	if now := p.pair(); now.State != "waiting" {
		var answer struct {
			DeviceCode      string `json:"device_code"`
			UserCode        string `json:"user_code"`
			VerificationURI string `json:"verification_uri"`
			ExpiresIn       loose  `json:"expires_in"`
			Interval        loose
		}
		// Only this scope may sign in with a code.
		err := p.post(r.Context(), "/device/authorize", "", object{"scope": "tv"}, &answer)
		if err == nil && (answer.DeviceCode == "" || answer.UserCode == "" || !isPairAddress(answer.VerificationURI)) {
			err = errors.New("/device/authorize: no code, or not Pocket Casts' own address, in the answer")
		}
		started := &pairing{State: "failed"}
		if err != nil {
			log.Printf("Pocket Casts: %v", err)
		} else {
			lasts := pairFor
			if answer.ExpiresIn.Value > 0 {
				lasts = min(lasts, time.Duration(answer.ExpiresIn.Value)*time.Second)
			}
			started = &pairing{State: "waiting", Code: answer.UserCode, Link: answer.VerificationURI, Until: time.Now().Add(lasts)}
		}
		p.mu.Lock()
		p.pairing = started
		p.mu.Unlock()
		if err == nil {
			go p.await(started, answer.DeviceCode, max(p.least, time.Duration(min(answer.Interval.Value, 600))*time.Second))
		}
	}
	http.Redirect(w, r, "/podcasts/connect", http.StatusSeeOther)
}

// pair is the last sign-in, or an empty one.
func (p *pocketCasts) pair() pairing {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.pairing == nil {
		return pairing{}
	}
	return *p.pairing
}

// await asks whether a sign-in was approved until it was, or its code ends.
func (p *pocketCasts) await(own *pairing, device string, every time.Duration) {
	ctx, cancel := context.WithDeadline(context.Background(), own.Until)
	defer cancel()
	var answer tokens
	state := "waiting"
	for state == "waiting" {
		if !wait(ctx, every) {
			state = "expired"
			break
		}
		answer = tokens{}
		err := p.post(ctx, "/user/token", "", object{"device_code": device, "grant_type": "urn:ietf:params:oauth:grant-type:device_code"}, &answer)
		var status *statusError
		switch refused := errors.As(err, &status); {
		case err == nil && answer.RefreshToken != "":
			state = "connected"
		case err == nil:
			log.Print("Pocket Casts: /user/token: no refresh token in the answer")
			state = "failed"
		case !refused || status.code >= 500 || status.code == http.StatusTooManyRequests:
			// It may answer next time.
		case tokenError(status.body) == "authorization_pending":
		case tokenError(status.body) == "slow_down":
			every += 5 * time.Second
		case tokenError(status.body) == "expired_token":
			state = "expired"
		case tokenError(status.body) == "access_denied":
			state = "refused"
		default:
			log.Printf("Pocket Casts: %v", err)
			state = "failed"
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.pairing != own {
		return // Another was started since.
	}
	if state == "connected" {
		if err := p.store.setSetting(context.Background(), podcastToken, answer.RefreshToken); err != nil {
			log.Printf("Pocket Casts: %v", err)
			state = "failed"
		} else {
			p.hold(answer)
			p.sync()
		}
	}
	own.State = state
}
