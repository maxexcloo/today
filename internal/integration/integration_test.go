package integration_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/maxexcloo/today/internal/integration"
)

// fake is an integration that counts what is asked of it.
type fake struct {
	*integration.Job
	meta      integration.Meta
	connected bool
}

func (f *fake) Meta() integration.Meta         { return f.meta }
func (f *fake) Connected(context.Context) bool { return f.connected }

// plain is one that can only sync.
type plain struct{ asked, started int }

func (p *plain) Meta() integration.Meta         { return integration.Meta{ID: "plain", Configured: true} }
func (p *plain) Start(context.Context)          { p.started++ }
func (p *plain) Status() integration.Status     { return integration.Status{ID: "plain"} }
func (p *plain) SyncNow()                       { p.asked++ }
func (p *plain) Connected(context.Context) bool { return false }

func made(id string, configured bool, update func(context.Context) error) *fake {
	return &fake{Job: integration.NewJob(id, strings.ToUpper(id), time.Hour, update), meta: integration.Meta{ID: id, Name: strings.ToUpper(id), Section: "News", Source: id, Configured: configured}, connected: true}
}

func TestRegistryStartsSyncsAndStopsWhatIsSetUp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var one, off, two atomic.Int32
		count := func(runs *atomic.Int32) func(context.Context) error {
			return func(context.Context) error { runs.Add(1); return nil }
		}
		var r integration.Registry
		p := &plain{}
		r.Add(made("one", true, count(&one)), made("off", false, count(&off)), made("two", true, count(&two)), p)
		expect := func(when string, ones, twos int32) {
			t.Helper()
			synctest.Wait()
			if one.Load() != ones || two.Load() != twos || off.Load() != 0 {
				t.Errorf("%s: ran %d, %d and %d times", when, one.Load(), two.Load(), off.Load())
			}
		}
		expect("before it starts", 0, 0)
		if reports := r.Reports(); len(reports) != 0 {
			t.Errorf("got %+v before anything ran", reports)
		}

		ctx, stop := context.WithCancel(t.Context())
		r.Start(ctx)
		expect("at the start", 1, 1)
		if p.started != 1 {
			t.Errorf("started %d times", p.started)
		}
		r.SyncNow("one", "off", "unknown")
		expect("one asked to sync", 2, 1)
		r.SyncNow()
		expect("all asked to sync", 3, 2)
		if p.asked != 1 {
			t.Errorf("asked %d times", p.asked)
		}
		r.SendNow("two", "plain", "off", "unknown")
		expect("one asked to send", 3, 3)
		time.Sleep(time.Hour)
		expect("an hour later", 4, 4)
		var names []string
		for _, s := range r.Reports() {
			names = append(names, s.Name)
			if s.Failed || !s.Updated.Equal(time.Now()) || !s.Next.Equal(time.Now().Add(time.Hour)) {
				t.Errorf("got %+v", s)
			}
		}
		if !slices.Equal(names, []string{"ONE", "TWO"}) {
			t.Errorf("got %q", names)
		}
		stop()
		synctest.Wait()
		r.SyncNow()
		time.Sleep(3 * time.Hour)
		expect("after it stopped", 4, 4)
	})
}

func TestRegistryKnowsItsIntegrations(t *testing.T) {
	var r integration.Registry
	on, off := made("on", true, nil), made("off", false, nil)
	r.Add(on, off)
	for id, want := range map[string]bool{"on": true, "off": false, "other": false, "": false} {
		if r.Has(id) != want || r.Connected(t.Context(), id) != want {
			t.Errorf("%q is set up: %v", id, r.Has(id))
		}
	}
	on.connected = false
	if r.Connected(t.Context(), "on") {
		t.Error("connected without a sign-in")
	}
	if r.Name("off") != "OFF" || r.Name("other") != "" || r.Section("on") != "News" || r.Section("") != "" || r.Section("other") != "" {
		t.Error("wrong names or sections")
	}
	if _, ok := integration.Find[integration.Sender](&r, "off"); ok {
		t.Error("found one that isn't set up")
	}
	if _, ok := integration.Find[integration.Shelf](&r, "on"); ok {
		t.Error("found what it can't do")
	}
	if found := integration.Each[integration.Reporter](&r); len(found) != 1 || len(r.All()) != 2 {
		t.Errorf("found %d of %d", len(found), len(r.All()))
	}
	for name, again := range map[string]*fake{"twice": made("on", true, nil), "without an ID": made("", true, nil)} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("registered one %s", name)
				}
			}()
			r.Add(again)
		}()
	}
}

func TestJobKeepsHowItWent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var failing atomic.Bool
		j := integration.NewJob("one", "One", time.Hour, func(context.Context) error {
			if failing.Load() {
				return errors.New("no stories")
			}
			return nil
		})
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		j.Start(ctx)
		synctest.Wait()
		worked := time.Now()
		if s := j.Status(); s.ID != "one" || s.Failed || s.LastError != "" || !s.Updated.Equal(worked) {
			t.Errorf("got %+v", s)
		}
		failing.Store(true)
		time.Sleep(time.Hour)
		synctest.Wait()
		if s := j.Status(); !s.Failed || s.LastError != "no stories" || !s.Updated.Equal(worked) || !s.Next.Equal(worked.Add(2*time.Hour)) {
			t.Errorf("got %+v", s)
		}
		// Asking many times at once runs it once, and one that works clears the failure.
		failing.Store(false)
		for range 5 {
			j.SyncNow()
		}
		synctest.Wait()
		if s := j.Status(); s.Failed || s.LastError != "" || !s.Updated.Equal(worked.Add(time.Hour)) {
			t.Errorf("got %+v", s)
		}
	})
}

func TestStatusCanBeReadWhileItIsNoted(t *testing.T) {
	var tracker integration.Tracker
	tracker.Track("one", "One")
	done := make(chan bool)
	go func() {
		defer close(done)
		for range 1000 {
			tracker.Note(time.Hour, errors.New("failed"))
			tracker.Note(time.Hour, nil)
		}
	}()
	for range 1000 {
		if s := tracker.Status(); s.Failed != (s.LastError != "") {
			t.Fatalf("got half of one: %+v", s)
		}
	}
	<-done
}

func TestStatusesTogether(t *testing.T) {
	now := time.Now()
	got := integration.Together("ai", "AI",
		integration.Status{Name: "Ranking", Updated: now, Next: now.Add(2 * time.Hour)},
		integration.Status{Name: "Briefing", Updated: now.Add(-time.Hour), Next: now.Add(time.Hour), Failed: true, LastError: "no reply"},
		integration.Status{Name: "Not Run Yet"})
	want := integration.Status{ID: "ai", Name: "AI", Updated: now, Next: now.Add(time.Hour), Failed: true, LastError: "Briefing: no reply"}
	if got != want {
		t.Errorf("got %+v", got)
	}
}

func TestErrorsLeakNoSecrets(t *testing.T) {
	const secret, private = "made-up-key", "reader@example.com"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		w.Write([]byte("no access with " + r.Header.Get("Authorization") + r.Header.Get("X-Auth-Token") + " for " + private))
	}))
	defer server.Close()
	for _, header := range []http.Header{{"Authorization": {"Bearer " + secret}}, {"X-Auth-Token": {secret}}} {
		_, err := integration.Request(t.Context(), server.Client(), http.MethodGet, server.URL+"/v1?key="+secret, header, nil)
		if !integration.IsStatus(err, http.StatusForbidden) || strings.Contains(err.Error(), secret) {
			t.Errorf("got %v", err)
		}
		if why := integration.Explain(errors.Join(err, errors.New("another"))); why != "answered 403 Forbidden; another" {
			t.Errorf("explained as %q", why)
		}
	}
	server.Close()
	_, err := integration.Request(t.Context(), http.DefaultClient, http.MethodGet, server.URL+"/v1?key="+secret, nil, nil)
	if why := integration.Explain(err); err == nil || strings.Contains(why, secret) || !strings.HasSuffix(why, "couldn't be reached") {
		t.Errorf("explained as %q", why)
	}
}
