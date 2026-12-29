package youtube

import (
	"context"
	"time"
)

const RetryEvery = retryEvery

var ErrConnect = errConnect

// SetTokenURL sets where Google refreshes the sign-in.
func (y *Service) SetTokenURL(address string) { y.oauth.Endpoint.TokenURL = address }

// ForgetQueue has the Today playlist read the next time.
func (y *Service) ForgetQueue() { y.queue.at = time.Time{} }

// Seconds is a length YouTube gave.
func Seconds(length string) int { return seconds(length) }

// SyncAll does what the loop does when everything is due.
func (y *Service) SyncAll(ctx context.Context) error {
	y.Reset()
	return y.sync(ctx)
}

// ReadLikesAgain reads the ratings as if that were due.
func (y *Service) ReadLikesAgain(ctx context.Context) error {
	y.ratings = ratings{}
	return y.ReadLikes(ctx)
}

// Pass has so long pass since the subscriptions were read or their channels tried.
func (y *Service) Pass(d time.Duration, read bool) {
	if read {
		y.subscribed.read = y.subscribed.read.Add(-d)
	} else {
		y.subscribed.tried = y.subscribed.tried.Add(-d)
	}
}

// ReadSubscriptions reads them as if that were due.
func (y *Service) ReadSubscriptions(ctx context.Context) error {
	_, _, _, err := y.readSubscriptions(ctx)
	return err
}
