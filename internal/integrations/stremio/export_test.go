package stremio

import "time"

var ErrConnect = errConnect

// Pass has so long pass since the shows' episodes were read.
func (s *Service) Pass(d time.Duration) {
	for id, read := range s.episodesRead {
		s.episodesRead[id] = read.Add(-d)
	}
}
