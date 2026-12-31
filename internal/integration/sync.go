package integration

import (
	"context"
	"log"
	"sync/atomic"
	"time"
)

// Settles is how long YouTube can take to show a change sent to it. Pocket Casts is given as long.
const Settles = 5 * time.Minute

// Signal wakes a loop. One already waiting covers another.
type Signal struct {
	kick       chan struct{}
	everything atomic.Bool
}

// NewSignal is one for a loop that waits with it.
func NewSignal() *Signal { return &Signal{kick: make(chan struct{}, 1)} }

// SendNow wakes the loop to send what is waiting.
func (s *Signal) SendNow() {
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

// SyncNow wakes the loop to read everything again too.
func (s *Signal) SyncNow() {
	s.everything.Store(true)
	s.SendNow()
}

// Everything is whether the loop was asked to read everything again since this was last called.
func (s *Signal) Everything() bool { return s.everything.Swap(false) }

// Wait is until the loop is woken or a time has passed. It is false once the context ends.
func (s *Signal) Wait(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-s.kick:
	case <-time.After(d):
	}
	return true
}

// Until is how long to wait for the next reading, which one that just failed also waits for.
func Until(read time.Time, every time.Duration) time.Duration {
	if left := time.Until(read.Add(every)); left > 0 {
		return left
	}
	return every
}

// Due is whether it is time for another reading. A round is timed from its first, and those after it were a little
// later, so one that is nearly due is read with the rest rather than a whole round late.
func Due(read time.Time, every time.Duration) bool { return time.Since(read) >= every-every/10 }

// Pause waits, and is false once the context ends.
func Pause(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// Job runs an update now and then at every interval, or sooner when asked, keeping how each went.
type Job struct {
	*Signal
	Tracker
	every  time.Duration
	update func(context.Context) error
}

// NewJob is one that isn't running yet.
func NewJob(id, name string, every time.Duration, update func(context.Context) error) *Job {
	j := &Job{Signal: NewSignal(), every: every, update: update}
	j.Track(id, name)
	return j
}

// Run runs the job until the context ends.
func (j *Job) Run(ctx context.Context) {
	for {
		err := j.update(ctx)
		if ctx.Err() != nil {
			return
		}
		j.Note(j.every, err)
		if err != nil {
			log.Printf("%s: %v", j.Status().Name, err)
		}
		if !j.Wait(ctx, j.every) {
			return
		}
	}
}

// Start runs the job in the background.
func (j *Job) Start(ctx context.Context) { go j.Run(ctx) }

// Reports is the job's status for the footer.
func (j *Job) Reports() []Status { return []Status{j.Status()} }
