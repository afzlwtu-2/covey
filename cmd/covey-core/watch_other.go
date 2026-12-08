//go:build !linux

// Directory watching where inotify is unavailable: a once-a-minute check.
package main

import (
	"context"
	"time"
)

func watchDir(ctx context.Context, _ string) <-chan struct{} {
	wake := make(chan struct{}, 1)
	go func() {
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				close(wake)
				return
			case <-t.C:
				select {
				case wake <- struct{}{}:
				default:
				}
			}
		}
	}()
	return wake
}
