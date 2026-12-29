// Package trakt brings new episodes of the reader's shows and their watchlist from Trakt, to open in Stremio. It
// only reads: nothing pressed here is sent there.
package trakt

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/maxexcloo/today/internal/config"
	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
)

const (
	early        = 5 * time.Minute // How long before it expires an access token is replaced.
	every        = 30 * time.Minute
	tokenSetting = "trakt-token"
)

var (
	errConnect      = errors.New("Trakt refused the sign-in, so connect it again")
	errDisconnected = errors.New("Trakt isn't connected")
)

// Service is the reader's Trakt account.
type Service struct {
	*integration.Signal
	integration.Tracker

	API   string        // Where Trakt's own is, which tests replace.
	Least time.Duration // Between asking whether a sign-in was approved.

	client *http.Client
	conf   config.Trakt
	store  *store.Store

	mu      sync.Mutex // Guards the sign-in, here and as it is stored.
	pairing *integration.Pairing
}

// New is one that isn't started yet.
func New(conf config.Trakt, client *http.Client, st *store.Store) *Service {
	own := *client
	// A redirect could carry a token or the secret elsewhere.
	own.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	s := &Service{Signal: integration.NewSignal(), API: "https://api.trakt.tv", Least: 5 * time.Second, client: &own, conf: conf, store: st}
	s.Track(integration.Trakt, "Trakt")
	return s
}

// Meta describes it.
func (s *Service) Meta() integration.Meta {
	return integration.Meta{ID: integration.Trakt, Name: "Trakt", Section: "Media", Source: "trakt", Label: "TV & Film", Configured: s.conf.ID != "", Connectable: true,
		Env: []string{"TRAKT_CLIENT_ID", "TRAKT_CLIENT_SECRET"}}
}

// Prompt offers to sign in.
func (s *Service) Prompt() integration.Prompt {
	return integration.Prompt{Address: "/trakt/connect", Use: "Add new episodes of your shows and your Trakt watchlist.",
		Soon: "Your new episodes and watchlist will be here within a few minutes."}
}

// Routes are those of the sign-in.
func (s *Service) Routes() map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{"POST /trakt/connect": s.connect}
}

// Connected is whether the reader has signed in.
func (s *Service) Connected(ctx context.Context) bool {
	if s.conf.ID == "" {
		return false
	}
	saved, err := s.store.Setting(ctx, tokenSetting)
	return err == nil && saved != ""
}

// Disconnect forgets the sign-in. Episodes and the watchlist stay for the next one.
func (s *Service) Disconnect(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.store.SetSetting(ctx, tokenSetting, ""); err != nil {
		return err
	}
	s.pairing = nil
	s.Rest()
	return nil
}

// Reports is its status for the footer.
func (s *Service) Reports() []integration.Status { return []integration.Status{s.Status()} }

// Start keeps episodes and the watchlist up to date in the background.
func (s *Service) Start(ctx context.Context) { go s.run(ctx) }

func (s *Service) run(ctx context.Context) {
	for {
		if s.Connected(ctx) {
			err := s.Sync(ctx)
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				log.Printf("Trakt: %v", err)
			}
			// One cut short by Disconnect didn't fail.
			if s.Connected(ctx) || errors.Is(err, errConnect) {
				s.Note(every, err)
			}
		}
		if !s.Wait(ctx, every) {
			return
		}
	}
}

// request sends one request. Its errors never hold what was sent or answered, as either can have a token or the
// secret in it.
func (s *Service) request(ctx context.Context, method, path, access string, body, into any) error {
	header := http.Header{"Accept": {"application/json"}, "Trakt-Api-Key": {s.conf.ID}, "Trakt-Api-Version": {"2"}, "User-Agent": {"today"}}
	if access != "" {
		header.Set("Authorization", "Bearer "+access)
	}
	content, err := integration.Request(ctx, s.client, method, s.API+path, header, body)
	var status *integration.StatusError
	if errors.As(err, &status) {
		return &integration.StatusError{Code: status.Code, Message: fmt.Sprintf("%s: %d %s", path, status.Code, http.StatusText(status.Code))}
	}
	if err != nil {
		return err
	}
	if json.Unmarshal(content, into) != nil {
		return fmt.Errorf("%s: the answer couldn't be read", path)
	}
	return nil
}

// token is a sign-in as Trakt gives it, and as it is stored.
type token struct {
	Access  string `json:"access_token"`
	Refresh string `json:"refresh_token"`
	Lasts   int64  `json:"expires_in"`
	Created int64  `json:"created_at"`
}

// encoded is the token to store.
func (t token) encoded() (string, error) {
	if t.Created <= 0 {
		t.Created = time.Now().Unix()
	}
	kept, err := json.Marshal(t)
	return string(kept), err
}

// fresh is whether it can still be used. One that doesn't say for how long can be until it is rejected.
func (t token) fresh() bool {
	return t.Access != "" && (t.Lasts <= 0 || time.Now().Add(early).Unix() < t.Created+t.Lasts)
}

// access is an access token other than the rejected one, asked for with the refresh token if needed.
func (s *Service) access(ctx context.Context, rejected string) (string, error) {
	saved, err := s.store.Setting(ctx, tokenSetting)
	if err != nil {
		return "", err
	}
	if saved == "" {
		return "", errDisconnected
	}
	var held token
	if json.Unmarshal([]byte(saved), &held) != nil {
		return "", errors.New("the sign-in kept here couldn't be read, so connect Trakt again")
	}
	if held.fresh() && held.Access != rejected {
		return held.Access, nil
	}
	// A refresh token works only once, so from here the new one must be kept even while the app stops.
	ctx = context.WithoutCancel(ctx)
	const path = "/oauth/token"
	var next token
	err = s.request(ctx, http.MethodPost, path, "", integration.Object{
		"client_id": s.conf.ID, "client_secret": s.conf.Secret, "grant_type": "refresh_token", "refresh_token": held.Refresh,
	}, &next)
	refused := integration.IsStatus(err, http.StatusBadRequest) || integration.IsStatus(err, http.StatusUnauthorized) || integration.IsStatus(err, http.StatusForbidden)
	kept := ""
	if refused {
		log.Printf("Trakt: %v", err)
	} else if err != nil {
		return "", err
	} else if next.Access == "" {
		return "", errors.New(path + ": no access token in the answer")
	} else {
		next.Refresh = cmp.Or(next.Refresh, held.Refresh)
		if kept, err = next.encoded(); err != nil {
			return "", err
		}
	}
	// The reader may have signed in again or out since.
	s.mu.Lock()
	defer s.mu.Unlock()
	swapped, err := s.store.SwapSetting(ctx, tokenSetting, saved, kept)
	if err != nil || !swapped {
		return "", cmp.Or(err, errors.New(path+": the sign-in changed meanwhile"))
	}
	if refused {
		return "", errConnect
	}
	return next.Access, nil
}

// read asks for something of the account's, again with a new access token if the first is rejected.
func (s *Service) read(ctx context.Context, path string, into any) error {
	access, err := s.access(ctx, "")
	if err != nil {
		return err
	}
	if err = s.request(ctx, http.MethodGet, path, access, nil, into); !integration.IsStatus(err, http.StatusUnauthorized) {
		return err
	}
	if access, err = s.access(ctx, access); err != nil {
		return err
	}
	return s.request(ctx, http.MethodGet, path, access, nil, into)
}
