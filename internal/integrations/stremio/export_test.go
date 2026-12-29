package stremio

import "time"

var (
	ErrConnect   = errConnect
	WatchedAmong = watchedAmong
)

// Pass has so long pass since the shows' episodes were read.
func (s *Service) Pass(d time.Duration) {
	for id, a := range s.answers {
		a.at = a.at.Add(-d)
		s.answers[id] = a
	}
}
