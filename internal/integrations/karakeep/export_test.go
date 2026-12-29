package karakeep

import (
	"context"

	"github.com/maxexcloo/today/internal/store"
)

// SyncTabs reads the second account.
func (k *Service) SyncTabs(ctx context.Context) error { return k.tabs.read(ctx) }

// WriteToTabs tries to change something in the second account.
func (k *Service) WriteToTabs(ctx context.Context, method, path string) error {
	return k.tabs.call(ctx, method, path, nil, nil)
}

func (k *Service) CheckGone(ctx context.Context, i store.Item) error { return k.checkGone(ctx, i) }
