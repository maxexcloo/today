package miniflux

import (
	"context"
	"sync"
)

func (m *Service) Reading() *sync.Mutex { return &m.reading }

func (m *Service) ReadChanges(ctx context.Context) error { return m.readChanges(ctx) }
