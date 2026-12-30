package hn

import "time"

var Update = (*Service).update

// Pass has so long pass since the last two days' stories were refreshed.
func (s *Service) Pass(d time.Duration) { s.refreshed = s.refreshed.Add(-d) }
