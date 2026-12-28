package pocketcasts

import (
	"context"
	"errors"
	"log"
	"net/http"
	"net/url"
	"time"

	"github.com/maxexcloo/today/internal/integration"
)

// isPairAddress is whether an address to approve a sign-in at is Pocket Casts' own.
func isPairAddress(address string) bool {
	link, err := url.Parse(address)
	return err == nil && link.Scheme == "https" && link.Host == "pocketcasts.com" && link.User == nil
}

// connect asks for a code and waits for its approval, which the page it goes to shows.
func (p *Service) connect(w http.ResponseWriter, r *http.Request) {
	if now := p.Pairing(); now.State != "waiting" {
		var answer struct {
			DeviceCode      string `json:"device_code"`
			UserCode        string `json:"user_code"`
			VerificationURI string `json:"verification_uri"`
			ExpiresIn       loose  `json:"expires_in"`
			Interval        loose
		}
		// Only this scope may sign in with a code.
		err := p.post(r.Context(), "/device/authorize", "", integration.Object{"scope": "tv"}, &answer)
		if err == nil && (answer.DeviceCode == "" || answer.UserCode == "" || !isPairAddress(answer.VerificationURI)) {
			err = errors.New("/device/authorize: no code, or not Pocket Casts' own address, in the answer")
		}
		started := &integration.Pairing{State: "failed"}
		if err != nil {
			log.Printf("Pocket Casts: %v", err)
		} else {
			lasts := pairFor
			if answer.ExpiresIn.Value > 0 {
				lasts = min(lasts, time.Duration(answer.ExpiresIn.Value)*time.Second)
			}
			started = &integration.Pairing{State: "waiting", Code: answer.UserCode, Link: answer.VerificationURI, Until: time.Now().Add(lasts)}
		}
		p.mu.Lock()
		p.pairing = started
		p.mu.Unlock()
		if err == nil {
			go p.await(started, answer.DeviceCode, max(p.Least, time.Duration(min(answer.Interval.Value, 600))*time.Second))
		}
	}
	http.Redirect(w, r, "/podcasts/connect", http.StatusSeeOther)
}

// Pairing is the last sign-in, or an empty one.
func (p *Service) Pairing() integration.Pairing {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.pairing == nil {
		return integration.Pairing{}
	}
	return *p.pairing
}

// await asks whether a sign-in was approved until it was, or its code ends.
func (p *Service) await(own *integration.Pairing, device string, every time.Duration) {
	ctx, cancel := context.WithDeadline(context.Background(), own.Until)
	defer cancel()
	var answer tokens
	state := "waiting"
	for state == "waiting" {
		if !integration.Pause(ctx, every) {
			state = "expired"
			break
		}
		answer = tokens{}
		err := p.post(ctx, "/user/token", "", integration.Object{"device_code": device, "grant_type": "urn:ietf:params:oauth:grant-type:device_code"}, &answer)
		var status *integration.StatusError
		switch refused := errors.As(err, &status); {
		case err == nil && answer.RefreshToken != "":
			state = "connected"
		case err == nil:
			log.Print("Pocket Casts: /user/token: no refresh token in the answer")
			state = "failed"
		case !refused || status.Code >= 500 || status.Code == http.StatusTooManyRequests:
			// It may answer next time.
		case tokenError(status.Body) == "authorization_pending":
		case tokenError(status.Body) == "slow_down":
			every += 5 * time.Second
		case tokenError(status.Body) == "expired_token":
			state = "expired"
		case tokenError(status.Body) == "access_denied":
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
		if err := p.store.SetSetting(context.Background(), podcastToken, answer.RefreshToken); err != nil {
			log.Printf("Pocket Casts: %v", err)
			state = "failed"
		} else {
			p.hold(answer)
			p.SendNow()
		}
	}
	own.State = state
}
