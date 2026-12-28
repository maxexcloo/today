package integration

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

// Status is how an integration's syncs are going.
type Status struct {
	ID, Name  string
	Updated   time.Time // When it last worked.
	Next      time.Time // When it runs again, or zero before the first is over.
	Failed    bool
	LastError string // Why, without any of what was sent or answered.
}

// Tracker keeps a status for others to read while a sync runs.
type Tracker struct {
	mu     sync.Mutex
	status Status
}

// Track sets what is tracked.
func (t *Tracker) Track(id, name string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.status.ID, t.status.Name = id, name
}

// Note keeps how a sync went, and when the next one is.
func (t *Tracker) Note(every time.Duration, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.status.Failed, t.status.LastError, t.status.Next = err != nil, Explain(err), time.Now().Add(every)
	if err == nil {
		t.status.Updated = time.Now()
	}
}

// Rest forgets a failure and when the next sync is, as none follows until the service is connected again.
func (t *Tracker) Rest() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.status.Failed, t.status.LastError, t.status.Next = false, "", time.Time{}
}

// Status is the last one noted.
func (t *Tracker) Status() Status {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.status
}

// Together is one status for several parts: it failed if any did, and what comes next is the first to.
func Together(id, name string, parts ...Status) Status {
	s := Status{ID: id, Name: name}
	var reasons []string
	for _, p := range parts {
		if p.Updated.After(s.Updated) {
			s.Updated = p.Updated
		}
		if s.Next.IsZero() || !p.Next.IsZero() && p.Next.Before(s.Next) {
			s.Next = p.Next
		}
		if p.Failed {
			s.Failed = true
			reasons = append(reasons, p.Name+": "+p.LastError)
		}
	}
	s.LastError = strings.Join(reasons, "; ")
	return s
}

// Explain is an error as text for a page. An answer or an address can have a token or the reader's own
// details in it, so only the kind of failure and where it was are given of those. The log has the rest.
func Explain(err error) string {
	var joined interface{ Unwrap() []error }
	var status *StatusError
	var failed *url.Error
	switch {
	case err == nil:
		return ""
	case errors.As(err, &joined):
		var reasons []string
		for _, each := range joined.Unwrap() {
			if reason := Explain(each); !slices.Contains(reasons, reason) {
				reasons = append(reasons, reason)
			}
		}
		return strings.Join(reasons, "; ")
	case errors.As(err, &status):
		return fmt.Sprintf("answered %d %s", status.Code, http.StatusText(status.Code))
	case errors.As(err, &failed):
		why := "couldn't be reached"
		if failed.Timeout() || errors.Is(err, context.DeadlineExceeded) {
			why = "took too long to answer"
		}
		if address, err := url.Parse(failed.URL); err == nil && address.Host != "" {
			return address.Host + " " + why
		}
		return why
	}
	return err.Error()
}
