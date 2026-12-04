package server

import (
	"context"
	"time"

	"github.com/tiller-router/tiller-router/internal/store"
)

type activityStorageSnapshot struct {
	store.ActivityStorage
	OtherBytes   int64     `json:"other_bytes"`
	CalculatedAt time.Time `json:"calculated_at"`
}

// The cache and refresh state are guarded by Server.activityStorageMu.
type activityStorageCache struct {
	snapshot *activityStorageSnapshot
	refresh  *activityStorageRefresh
	version  uint64
}

type activityStorageRefresh struct {
	done     chan struct{}
	snapshot *activityStorageSnapshot
	err      error
	version  uint64
}

func (s *Server) cachedActivityStorage(accountID string) *activityStorageSnapshot {
	s.activityStorageMu.Lock()
	defer s.activityStorageMu.Unlock()
	if entry := s.activityStorage[accountID]; entry != nil {
		return entry.snapshot
	}
	return nil
}

func (s *Server) invalidateActivityStorage(accountID string) {
	s.activityStorageMu.Lock()
	defer s.activityStorageMu.Unlock()
	if entry := s.activityStorage[accountID]; entry != nil {
		entry.version++
		entry.snapshot = nil
	}
}

func (s *Server) refreshActivityStorage(ctx context.Context, sc *store.Scope) (*activityStorageSnapshot, error) {
	for ctx.Err() == nil {
		s.activityStorageMu.Lock()
		if s.activityStorage == nil {
			s.activityStorage = make(map[string]*activityStorageCache)
		}
		entry := s.activityStorage[sc.AccountID()]
		if entry == nil {
			entry = &activityStorageCache{}
			s.activityStorage[sc.AccountID()] = entry
		}
		refresh := entry.refresh
		if refresh == nil {
			refresh = &activityStorageRefresh{done: make(chan struct{}), version: entry.version}
			entry.refresh = refresh
			go s.calculateActivityStorage(sc, entry, refresh)
		}
		s.activityStorageMu.Unlock()

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-refresh.done:
			s.activityStorageMu.Lock()
			current := refresh.version == entry.version
			s.activityStorageMu.Unlock()
			if current {
				return refresh.snapshot, refresh.err
			}
		}
	}
	return nil, ctx.Err()
}

func (s *Server) calculateActivityStorage(sc *store.Scope, entry *activityStorageCache, refresh *activityStorageRefresh) {
	// A browser leaving Settings must not cancel a refresh shared by other
	// requests or the hourly job.
	parent := s.backgroundCtx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	if refresh.err = s.flushActivity(ctx); refresh.err == nil {
		var sizes store.ActivityStorage
		sizes, refresh.err = sc.ActivityStorage(ctx)
		if refresh.err == nil {
			refresh.snapshot = &activityStorageSnapshot{
				ActivityStorage: sizes,
				OtherBytes:      sizes.TotalBytes - sizes.ErrorBodyBytes - sizes.MessageBodyBytes,
				CalculatedAt:    time.Now().UTC(),
			}
		}
	}
	s.activityStorageMu.Lock()
	defer s.activityStorageMu.Unlock()
	// Clear invalidates any calculation already in progress. Its waiters
	// join a new calculation once this one finishes.
	if refresh.snapshot != nil && refresh.version == entry.version {
		entry.snapshot = refresh.snapshot
	}
	entry.refresh = nil
	close(refresh.done)
}
