package pocketcasts

import "time"

const (
	LongestPause = longestPause
	UserFiles    = userFiles

	SortNewest = sortNewest
	SortOldest = sortOldest

	StatusInProgress = statusInProgress
	StatusPlayed     = statusPlayed
	StatusUnplayed   = statusUnplayed
)

var ErrConnect = errConnect

func (p *Service) SlowDown(after string) { p.slowDown(after) }

// Slowed is how long the last request to slow down was for, and when it ends.
func (p *Service) Slowed() (time.Duration, time.Time) { return p.pause, p.resume }

// DropAccess has the access token asked for again.
func (p *Service) DropAccess() { p.access = "" }

// HasAccess is whether an access token is held.
func (p *Service) HasAccess() bool { return p.access != "" }
