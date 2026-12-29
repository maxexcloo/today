package trakt

import (
	"context"
	"errors"
	"log"
	"net/http"
	"net/url"
	"time"

	"github.com/maxexcloo/today/internal/integration"
)

const (
	pairFor     = 10 * time.Minute // When Trakt doesn't say how long a code works.
	longestPair = time.Hour
	slowest     = time.Minute // Between asking whether a sign-in was approved.
)

// isPairAddress is whether an address to approve a sign-in at is Trakt's own.
func isPairAddress(address string) bool {
	link, err := url.Parse(address)
	return err == nil && link.Scheme == "https" && link.Host == "trakt.tv" && link.User == nil
}

// connect asks for a code and waits for its approval, which the page it goes to shows.
func (s *Service) connect(w http.ResponseWriter, r *http.Request) {
	if s.Pairing().State != "waiting" {
		const path = "/oauth/device/code"
		var answer struct {
			DeviceCode string `json:"device_code"`
			UserCode   string `json:"user_code"`
			Address    string `json:"verification_url"`
			ExpiresIn  int64  `json:"expires_in"`
			Interval   int64
		}
		err := s.request(r.Context(), http.MethodPost, path, "", integration.Object{"client_id": s.conf.ID}, &answer)
		if err == nil && (answer.DeviceCode == "" || answer.UserCode == "" || !isPairAddress(answer.Address)) {
			err = errors.New(path + ": no code, or not Trakt's own address, in the answer")
		}
		started := &integration.Pairing{State: "failed"}
		if err != nil {
			log.Printf("Trakt: %v", err)
		} else {
			lasts := pairFor
			if answer.ExpiresIn > 0 {
				lasts = min(time.Duration(min(answer.ExpiresIn, 1<<20))*time.Second, longestPair)
			}
			started = &integration.Pairing{State: "waiting", Code: answer.UserCode, Link: answer.Address, Until: time.Now().Add(lasts)}
		}
		s.mu.Lock()
		s.pairing = started
		s.mu.Unlock()
		if err == nil {
			go s.await(started, answer.DeviceCode, max(s.Least, min(time.Duration(min(answer.Interval, 1<<20))*time.Second, slowest)))
		}
	}
	http.Redirect(w, r, s.Prompt().Address, http.StatusSeeOther)
}

// Pairing is the last sign-in, or an empty one.
func (s *Service) Pairing() integration.Pairing {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pairing == nil {
		return integration.Pairing{}
	}
	return *s.pairing
}

// await asks whether a sign-in was approved until it was, or its code ends.
func (s *Service) await(own *integration.Pairing, device string, every time.Duration) {
	ctx, cancel := context.WithDeadline(context.Background(), own.Until)
	defer cancel()
	const path = "/oauth/device/token"
	var answer token
	state := "waiting"
	for state == "waiting" {
		if !integration.Pause(ctx, every) {
			state = "expired"
			break
		}
		answer = token{}
		err := s.request(ctx, http.MethodPost, path, "", integration.Object{"client_id": s.conf.ID, "client_secret": s.conf.Secret, "code": device}, &answer)
		var status *integration.StatusError
		switch {
		case err == nil && answer.Access != "" && answer.Refresh != "":
			state = "connected"
		case err == nil:
			log.Print("Trakt: " + path + ": no token in the answer")
			state = "failed"
		case !errors.As(err, &status) || status.Code >= 500:
			// It may answer next time.
		case status.Code == http.StatusBadRequest: // It waits to be approved.
		case status.Code == http.StatusTooManyRequests:
			every = min(2*every, slowest)
		case status.Code == http.StatusNotFound || status.Code == http.StatusConflict || status.Code == http.StatusGone:
			state = "expired"
		case status.Code == http.StatusTeapot:
			state = "refused"
		default:
			log.Printf("Trakt: %v", err)
			state = "failed"
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pairing != own {
		return // Another was started since, or it was disconnected.
	}
	if state == "connected" {
		kept, err := answer.encoded()
		if err == nil {
			err = s.store.SetSetting(context.Background(), tokenSetting, kept)
		}
		if err != nil {
			log.Printf("Trakt: %v", err)
			state = "failed"
		} else {
			s.SyncNow()
		}
	}
	own.State = state
}
