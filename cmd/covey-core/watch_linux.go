//go:build linux

// Wakes a goroutine when files land in a directory, using inotify (Linux and Android).
package main

import (
	"context"
	"os"
	"syscall"
	"time"
)

// watchDir signals on the returned channel whenever a file is written or moved into dir.
// Without inotify it falls back to checking once a minute.
func watchDir(ctx context.Context, dir string) <-chan struct{} {
	wake := make(chan struct{}, 1)
	signal := func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
	fd, err := syscall.InotifyInit1(syscall.IN_CLOEXEC | syscall.IN_NONBLOCK)
	if err == nil {
		if _, err = syscall.InotifyAddWatch(fd, dir, syscall.IN_CLOSE_WRITE|syscall.IN_MOVED_TO); err != nil {
			_ = syscall.Close(fd)
		}
	}
	if err != nil {
		go pollDir(ctx, signal)
		return wake
	}
	f := os.NewFile(uintptr(fd), "inotify:"+dir)
	go func() {
		<-ctx.Done()
		_ = f.Close()
	}()
	go func() {
		buf := make([]byte, 4096)
		for {
			if _, err := f.Read(buf); err != nil {
				if ctx.Err() != nil {
					close(wake)
					return
				}
				// The watch broke; keep alerts flowing by polling.
				pollDir(ctx, signal)
				close(wake)
				return
			}
			signal()
		}
	}()
	return wake
}

func pollDir(ctx context.Context, signal func()) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			signal()
		}
	}
}
