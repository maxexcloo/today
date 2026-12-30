// Package youtube keeps the reader's playlists and subscriptions in step with YouTube, and takes in the likes made
// and the lengths of videos there.
package youtube

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/maxexcloo/today/internal/config"
	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
	"golang.org/x/oauth2"
)

const (
	every      = 10 * time.Minute
	maxPages   = 200              // Of 50 each, and a playlist holds 5,000 videos at most.
	retryEvery = 30 * time.Minute // Of channels Miniflux couldn't add.
)

// tokenSetting holds the sign-in, and is empty without one.
const tokenSetting = "youtube-token"

var (
	errConnect      = errors.New("Google ended the sign-in, so connect YouTube again")
	errDisconnected = errors.New("YouTube isn't connected")
	errPages        = errors.New("YouTube gave too many pages")
)

// Service is the reader's YouTube account.
type Service struct {
	*integration.Signal
	integration.Tracker

	API      string                // Where YouTube's own is, which tests replace.
	ListSync *integration.ListSync // Keeps the lists here and there the same.

	client     *http.Client
	feeds      Feeds
	oauth      *oauth2.Config
	queue      queuePlaylist
	ratings    ratings
	store      *store.Store
	subscribed subscriptions
}

// Feeds is where the channels subscribed to have their feeds, as Miniflux does.
type Feeds interface {
	// KeepChannels removes the feeds of channels no longer subscribed to, when the subscriptions are whole, and
	// gives the category for them and the channels without a feed.
	KeepChannels(ctx context.Context, subscribed map[string]bool, whole bool) (category int64, missing []string, err error)
	// AddChannel adds a channel's feed. Again is whether to try one that failed later.
	AddChannel(ctx context.Context, category int64, channel string) (again bool, err error)
}

// queuePlaylist is what is known of the Today playlist that versions before this made behind Queue.
type queuePlaylist struct {
	listed     bool // Whether it was among the playlists last time.
	size, read int  // How many videos it has, and had when last read.
	at         time.Time
}

// New is one that isn't started yet. Public is this app's own address, where Google sends the reader back to.
// Without feeds, subscriptions aren't read.
func New(conf config.Google, public string, client *http.Client, st *store.Store, feeds Feeds) *Service {
	y := &Service{
		Signal: integration.NewSignal(),
		API:    "https://www.googleapis.com/youtube/v3",
		client: integration.KeyClient(client),
		feeds:  feeds,
		oauth: &oauth2.Config{
			ClientID: conf.ID, ClientSecret: conf.Secret, RedirectURL: public + "/youtube/callback",
			Endpoint: oauth2.Endpoint{AuthURL: "https://accounts.google.com/o/oauth2/v2/auth", TokenURL: "https://oauth2.googleapis.com/token"},
			Scopes:   []string{"https://www.googleapis.com/auth/youtube"},
		},
		store: st,
	}
	y.Track(integration.YouTube, "YouTube")
	y.ListSync = &integration.ListSync{Every: every, Service: integration.YouTube, Shelf: y, Signal: y.Signal, Store: st}
	return y
}

// Meta describes it.
func (y *Service) Meta() integration.Meta {
	return integration.Meta{ID: integration.YouTube, Name: "YouTube", Section: "Media", Source: "youtube", Label: "YouTube", Follows: "Channels", Configured: y.oauth.ClientID != "", Connectable: true,
		Env: []string{"GOOGLE_CLIENT_ID", "GOOGLE_CLIENT_SECRET", "PUBLIC_URL"}}
}

// Prompt offers to sign in.
func (y *Service) Prompt() integration.Prompt {
	return integration.Prompt{Address: "/youtube/connect", Use: "Add your subscriptions and playlists."}
}

// Routes are those of the sign-in.
func (y *Service) Routes() map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{"GET /youtube/callback": y.callback, "POST /youtube/connect": y.connect}
}

// OnMoved sets what else runs once videos left the Today playlist for another.
func (y *Service) OnMoved(moved func()) {
	y.ListSync.Settled = func(ctx context.Context) error {
		left, err := y.store.LeaveQueue(ctx)
		if left && err == nil {
			moved()
		}
		return err
	}
}

// Connected is whether the reader has signed in.
func (y *Service) Connected(ctx context.Context) bool {
	token, err := y.store.Setting(ctx, tokenSetting)
	return err == nil && token != ""
}

// Disconnect forgets the sign-in. Playlists, videos and what waits to be sent stay for the next one.
func (y *Service) Disconnect(ctx context.Context) error {
	if err := y.store.SetSetting(ctx, tokenSetting, ""); err != nil {
		return err
	}
	y.Rest()
	y.SyncNow() // Everything is read again once it is connected.
	return nil
}

func (y *Service) connect(w http.ResponseWriter, r *http.Request) {
	state := rand.Text()
	http.SetCookie(w, &http.Cookie{
		Name: "youtube-state", Value: state, Path: "/youtube", MaxAge: 600, HttpOnly: true, SameSite: http.SameSiteLaxMode,
		Secure: strings.HasPrefix(y.oauth.RedirectURL, "https:"),
	})
	// Google returns a refresh token only when it asks for consent.
	http.Redirect(w, r, y.oauth.AuthCodeURL(state, oauth2.AccessTypeOffline, oauth2.ApprovalForce), http.StatusSeeOther)
}

func (y *Service) callback(w http.ResponseWriter, r *http.Request) {
	state, err := r.Cookie("youtube-state")
	if err != nil || state.Value != r.FormValue("state") {
		http.Error(w, "That sign-in expired. Go back and connect YouTube again.", http.StatusBadRequest)
		return
	}
	token, err := y.oauth.Exchange(context.WithValue(r.Context(), oauth2.HTTPClient, y.client), r.FormValue("code"))
	if err != nil {
		log.Printf("YouTube sign-in: %v", err)
		http.Error(w, "Google didn't complete the sign-in. Go back and try again.", http.StatusBadGateway)
		return
	}
	encoded, _ := json.Marshal(token)
	if err := y.store.SetSetting(r.Context(), tokenSetting, string(encoded)); err != nil {
		integration.Fail(w, err)
		return
	}
	y.SendNow()
	http.Redirect(w, r, "/youtube", http.StatusSeeOther)
}

// Reports is its status for the footer.
func (y *Service) Reports() []integration.Status { return []integration.Status{y.Status()} }

// Start keeps the account's playlists and subscriptions the same here and there in the background.
func (y *Service) Start(ctx context.Context) { go y.run(ctx) }

func (y *Service) run(ctx context.Context) {
	for {
		if y.Everything() {
			y.Reset()
		}
		if y.Connected(ctx) {
			err := y.sync(ctx)
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				log.Printf("YouTube: %v", err)
			}
			// One cut short by Disconnect didn't fail.
			if y.Connected(ctx) || errors.Is(err, errConnect) {
				y.Note(integration.Until(y.ListSync.Read(), every), err)
			}
		}
		if !y.Wait(ctx, integration.Until(y.ListSync.Read(), every)) {
			return
		}
	}
}

// Reset has everything read the next time.
func (y *Service) Reset() {
	y.ListSync.Reset()
	y.queue.at, y.ratings, y.subscribed = time.Time{}, ratings{}, subscriptions{}
}

func (y *Service) sync(ctx context.Context) error {
	err := errors.Join(y.store.SettleLikes(ctx), y.ListSync.Sync(ctx), y.ReadQueue(ctx), y.SyncQueue(ctx), y.ReadLikes(ctx), y.ReadLengths(ctx))
	if y.feeds != nil {
		err = errors.Join(err, y.SyncSubscriptions(ctx))
	}
	if errors.Is(err, errConnect) {
		return errConnect // What came after it only failed for want of a sign-in.
	}
	return err
}

// signedIn is a client with the sign-in, which is renewed and kept when it has run out. One that Google ended is
// forgotten, so that the page offers to connect again.
func (y *Service) signedIn(ctx context.Context) (*http.Client, error) {
	saved, err := y.store.Setting(ctx, tokenSetting)
	if err != nil {
		return nil, err
	}
	if saved == "" {
		return nil, errDisconnected
	}
	var token oauth2.Token
	if err := json.Unmarshal([]byte(saved), &token); err != nil {
		return nil, err
	}
	ctx = context.WithValue(ctx, oauth2.HTTPClient, y.client)
	fresh, err := y.oauth.TokenSource(ctx, &token).Token()
	var refused *oauth2.RetrieveError
	ended := errors.As(err, &refused) && refused.ErrorCode == "invalid_grant"
	if refused != nil && !ended {
		return nil, fmt.Errorf("Google didn't renew the sign-in: %s", refused.Response.Status) // Its answer isn't for a page.
	}
	if err != nil && !ended {
		return nil, err
	}
	if ended || fresh.AccessToken != token.AccessToken {
		renewed := ""
		if !ended {
			encoded, _ := json.Marshal(fresh)
			renewed = string(encoded)
		}
		// The reader may have signed in again or out since.
		if swapped, err := y.store.SwapSetting(ctx, tokenSetting, saved, renewed); err != nil || !swapped {
			return nil, cmp.Or(err, errors.New("the sign-in changed meanwhile"))
		}
	}
	if ended {
		return nil, errConnect
	}
	return oauth2.NewClient(ctx, oauth2.StaticTokenSource(fresh)), nil
}

func (y *Service) call(ctx context.Context, method, path string, body, into any) error {
	client, err := y.signedIn(ctx)
	if err != nil {
		return err
	}
	content, err := integration.Request(ctx, client, method, y.API+path, nil, body)
	if reason(err) == "quotaExceeded" {
		// Everything waits for the next day's allowance, so this counts as YouTube being down
		// rather than as an answer about one video.
		address, _, _ := strings.Cut(path, "?")
		return fmt.Errorf("%s %s: YouTube's daily allowance is used up", method, address)
	}
	if err != nil || into == nil {
		return err
	}
	return json.Unmarshal(content, into)
}

// reason is why YouTube refused a request, from https://developers.google.com/youtube/v3/docs/errors.
func reason(err error) string {
	var status *integration.StatusError
	var answer struct {
		Error struct{ Errors []struct{ Reason string } }
	}
	if !errors.As(err, &status) || json.Unmarshal(status.Body, &answer) != nil || len(answer.Error.Errors) == 0 {
		return ""
	}
	return answer.Error.Errors[0].Reason
}
