package karakeep

import (
	"context"

	"github.com/maxexcloo/today/internal/store"
)

func (k *Service) CheckGone(ctx context.Context, i store.Item) error { return k.checkGone(ctx, i) }
