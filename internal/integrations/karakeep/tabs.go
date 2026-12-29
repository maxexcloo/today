package karakeep

import (
	"context"
	"errors"
	"net/http"

	"github.com/maxexcloo/today/internal/config"
	"github.com/maxexcloo/today/internal/integration"
	"github.com/maxexcloo/today/internal/store"
)

// tabs reads a second account that browser tabs are synced to, to mark what was opened there as read here. It runs
// apart, so that neither account holds the other up.
type tabs struct {
	*integration.Job
	account
	opened func()
	store  *store.Store
}

func newTabs(conf config.Service, client *http.Client, st *store.Store, opened func()) *tabs {
	own := integration.KeyClient(client)
	if own.Transport == nil {
		own.Transport = http.DefaultTransport
	}
	own.Transport = readOnly{own.Transport}
	t := &tabs{account: account{client: own, conf: conf}, opened: opened, store: st}
	t.Job = integration.NewJob(integration.Karakeep, "Synced Tabs", every, t.read)
	return t
}

// read takes in every bookmark there, or none if any page fails.
func (t *tabs) read(ctx context.Context) error {
	entries, _, err := t.bookmarks(ctx, "/bookmarks")
	if err != nil {
		return err
	}
	opened, err := t.store.OpenTabs(ctx, entries)
	if opened > 0 {
		t.opened()
	}
	return err
}

// readOnly refuses to send anything that could change the account.
type readOnly struct{ http.RoundTripper }

var errReadOnly = errors.New("this account is only ever read")

func (o readOnly) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method != http.MethodGet {
		return nil, errReadOnly
	}
	return o.RoundTripper.RoundTrip(r)
}
