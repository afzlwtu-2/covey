// Starts and stops optional long-lived services when the owner turns them on or off, independently of the transport listeners.
package main

import (
	"context"
	"covey/internal/storage"
	"time"
)

// agentWakeModules is touched by `modules enable|disable|restore`.
const agentWakeModules = "modules"

// watchModuleChanges tells this process's store about choices another process saved.
func watchModuleChanges(ctx context.Context, state string, s *storage.Store) {
	wake := watchDir(ctx, agentWakeDir(state, agentWakeModules))
	for {
		select {
		case <-ctx.Done():
			return
		case _, ok := <-wake:
			if !ok {
				return
			}
			s.NotifyModules()
		}
	}
}

// superviseModule runs start while enabled reports true, until ctx ends. start returns a channel
// closed when the service has stopped: the previous instance ends before a replacement opens the
// same socket or data. busy (optional) keeps a service that was turned off until its work ends.
func superviseModule(ctx context.Context, s *storage.Store, enabled, busy func() bool, start func(context.Context) <-chan struct{}) {
	for ctx.Err() == nil {
		changed := s.ModulesChanged()
		if enabled() {
			runModule(ctx, s, enabled, busy, start)
			continue
		}
		select {
		case <-ctx.Done():
		case <-changed:
		}
	}
}

// runModule runs one instance until it is turned off and no longer busy.
func runModule(ctx context.Context, s *storage.Store, enabled, busy func() bool, start func(context.Context) <-chan struct{}) {
	child, stop := context.WithCancel(ctx)
	done := start(child)
	defer func() {
		stop()
		<-done
	}()
	for ctx.Err() == nil {
		changed := s.ModulesChanged()
		var drained <-chan time.Time
		if !enabled() {
			if busy == nil || !busy() {
				return
			}
			drained = time.After(2 * time.Second)
		}
		select {
		case <-ctx.Done():
		case <-changed:
		case <-drained:
		}
	}
}
