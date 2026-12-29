// Package stremio brings what the reader is watching, their library and new episodes of its shows from Stremio. It
// only reads: nothing pressed here is sent there.
//
// Stremio has no documented API for accounts. This uses the one its own apps use, which can change without notice,
// so any field may be missing or wrong, and nothing missing clears anything here.
package stremio

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
)

const (
	every      = 30 * time.Minute
	keySetting = "stremio-auth-key"
	longest    = 16 << 10 // Of what the sign-in's form sends.
	signedOut  = 1        // Stremio's code for a key that no longer works.
)

var (
	errConnect      = errors.New("Stremio refused the sign-in, so connect it again")
	errDisconnected = errors.New("Stremio isn't connected")
)

// Service is the reader's Stremio account.
type Service struct {
	*integration.Signal
	integration.Tracker

	API      string // Where Stremio's own is, which tests replace, as they do the next.
	Cinemeta string // Where that is, which knows every show's episodes.

	client *http.Client // For Stremio, which is sent the key.
	open   *http.Client // For Cinemeta, which isn't.
	store  *store.Store

	mu      sync.Mutex // Guards the sign-in, here and as it is stored.
	pairing integration.Pairing
}

// New is one that isn't started yet.
func New(client *http.Client, st *store.Store) *Service {
	own := *client
	// A redirect could carry the password or key elsewhere.
	own.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	s := &Service{Signal: integration.NewSignal(), API: "https://api.strem.io", Cinemeta: "https://v3-cinemeta.strem.io", client: &own, open: client, store: st}
	s.Track(integration.Stremio, "Stremio")
	return s
}

// Meta describes it. It needs no setting up, only connecting.
func (s *Service) Meta() integration.Meta {
	return integration.Meta{ID: integration.Stremio, Name: "Stremio", Section: "Media", Source: "stremio", Label: "Stremio", Configured: true, Connectable: true}
}

// Prompt offers to sign in.
func (s *Service) Prompt() integration.Prompt {
	return integration.Prompt{Address: "/stremio/connect", Password: true, Use: "Add what you are watching, your library and new episodes of your shows.",
		Soon: "What you are watching, your library and new episodes will be here within a few minutes."}
}

// Routes are those of the sign-in.
func (s *Service) Routes() map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{"POST /stremio/connect": s.connect}
}

// Connected is whether the reader has signed in.
func (s *Service) Connected(ctx context.Context) bool {
	key, err := s.store.Setting(ctx, keySetting)
	return err == nil && key != ""
}

// Disconnect forgets the sign-in. Episodes, shows and films stay for the next one.
func (s *Service) Disconnect(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.store.SetSetting(ctx, keySetting, ""); err != nil {
		return err
	}
	s.pairing = integration.Pairing{}
	s.Rest()
	return nil
}

// Pairing is how the last sign-in went, or an empty one.
func (s *Service) Pairing() integration.Pairing {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pairing
}

// connect signs in with an email and password or a key, and keeps only the key. A Connect button elsewhere sends
// none of them, and leads to the form.
func (s *Service) connect(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, longest)
	// Only the body's, so that no address ever has one of these.
	email, password := strings.TrimSpace(r.PostFormValue("email")), r.PostFormValue("password")
	key := strings.Trim(strings.TrimSpace(r.PostFormValue("authKey")), `"'`) // Browsers copy it with its quotes.
	now := integration.Pairing{}
	if email != "" || password != "" || key != "" {
		var err error
		if key != "" {
			err = s.check(r.Context(), key)
		} else {
			key, err = s.login(r.Context(), email, password)
		}
		now.State = "connected"
		var refused refusal
		if errors.As(err, &refused) || integration.IsStatus(err, http.StatusBadRequest) || integration.IsStatus(err, http.StatusUnauthorized) {
			now.State = "refused"
		} else if err != nil {
			now.State = "failed"
		}
		if err != nil {
			log.Printf("Stremio: %v", err)
		}
	}
	s.mu.Lock()
	if now.State == "connected" {
		if err := s.store.SetSetting(r.Context(), keySetting, key); err != nil {
			log.Printf("Stremio: %v", err)
			now.State = "failed"
		} else {
			s.SyncNow()
		}
	}
	s.pairing = now
	s.mu.Unlock()
	http.Redirect(w, r, s.Prompt().Address, http.StatusSeeOther)
}

// login is the key that Stremio gives for an email and password.
func (s *Service) login(ctx context.Context, email, password string) (string, error) {
	var found struct{ AuthKey string }
	err := s.request(ctx, "login", integration.Object{"type": "Login", "email": email, "password": password}, &found)
	if err == nil && found.AuthKey == "" {
		err = errors.New("login: no key in the answer")
	}
	return found.AuthKey, err
}

// check is whether a key works, by asking for none of the library.
func (s *Service) check(ctx context.Context, key string) error {
	_, err := s.library(ctx, key, false)
	return err
}

// library is every title Stremio keeps for the reader, or none of them.
func (s *Service) library(ctx context.Context, key string, all bool) ([]json.RawMessage, error) {
	const path = "datastoreGet"
	var rows []json.RawMessage
	err := s.request(ctx, path, integration.Object{"authKey": key, "collection": "libraryItem", "ids": []string{}, "all": all}, &rows)
	if err == nil && rows == nil {
		err = errors.New(path + ": no library in the answer")
	}
	return rows, err
}

// refusal is an error Stremio answered with. Only its code is kept, as its words could quote what was sent.
type refusal struct {
	path string
	code int
}

func (r refusal) Error() string { return fmt.Sprintf("%s: refused with code %d", r.path, r.code) }

// request sends one request. Its errors never hold what was sent or answered, as either can have a password or the
// key in it.
func (s *Service) request(ctx context.Context, path string, body, into any) error {
	header := http.Header{"Accept": {"application/json"}, "User-Agent": {"today"}}
	content, err := integration.Request(ctx, s.client, http.MethodPost, s.API+"/api/"+path, header, body)
	var status *integration.StatusError
	if errors.As(err, &status) {
		return &integration.StatusError{Code: status.Code, Message: fmt.Sprintf("%s: %d %s", path, status.Code, http.StatusText(status.Code))}
	}
	if err != nil {
		return err
	}
	var answer struct{ Error, Result json.RawMessage }
	unread := fmt.Errorf("%s: the answer couldn't be read", path)
	if json.Unmarshal(content, &answer) != nil {
		return unread
	}
	// It refuses with a status of 200.
	if len(answer.Error) > 0 && !bytes.Equal(answer.Error, []byte("null")) {
		var why struct{ Code int }
		json.Unmarshal(answer.Error, &why) // Without one it is 0.
		return refusal{path, why.Code}
	}
	if len(answer.Result) == 0 || json.Unmarshal(answer.Result, into) != nil {
		return unread
	}
	return nil
}

// Reports is its status for the footer.
func (s *Service) Reports() []integration.Status { return []integration.Status{s.Status()} }

// Start keeps the library and episodes up to date in the background.
func (s *Service) Start(ctx context.Context) { go s.run(ctx) }

func (s *Service) run(ctx context.Context) {
	for {
		if s.Connected(ctx) {
			err := s.Sync(ctx)
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				log.Printf("Stremio: %v", err)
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

// read is the whole library. A key that no longer works is forgotten, so that the reader can connect again.
func (s *Service) read(ctx context.Context) ([]json.RawMessage, error) {
	key, err := s.store.Setting(ctx, keySetting)
	if err != nil {
		return nil, err
	}
	if key == "" {
		return nil, errDisconnected
	}
	rows, err := s.library(ctx, key, true)
	var refused refusal
	if !(errors.As(err, &refused) && refused.code == signedOut) && !integration.IsStatus(err, http.StatusUnauthorized) {
		return rows, err
	}
	// The reader may have signed in again or out since.
	s.mu.Lock()
	defer s.mu.Unlock()
	swapped, failed := s.store.SwapSetting(ctx, keySetting, key, "")
	if failed != nil || !swapped {
		return nil, cmp.Or(failed, errors.New("the sign-in changed meanwhile"))
	}
	return nil, errConnect
}
