// Tests unified gateway link-switch recovery and request pausing across concurrent callers.
package netgw

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"covey/internal/storage"
	"covey/internal/transport"
)

func TestLinkSwitcherPausesAndRecoversAcrossTransports(t *testing.T) {
	s, err := storage.Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	sw := NewLinkSwitcher(2 * time.Second)
	var recovered atomic.Bool
	go func() {
		time.Sleep(180 * time.Millisecond)
		recovered.Store(true)
	}()

	candidates := func(context.Context) ([]transport.Candidate, error) {
		return []transport.Candidate{
			{DeviceID: "peer-1", Transport: "lan", Endpoint: "192.168.1.9:9999"},
			{DeviceID: "peer-1", Transport: "relay", Endpoint: "relay.example:443"},
		}, nil
	}
	open := func(_ context.Context, c transport.Candidate) (net.Conn, error) {
		if c.Transport == "lan" {
			return nil, syscall.ENETUNREACH
		}
		if !recovered.Load() {
			return nil, syscall.ECONNRESET
		}
		a, b := net.Pipe()
		_ = b.Close()
		return a, nil
	}

	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			conn, chosen, err := sw.DialWithSwitch(context.Background(), s, "peer-1", candidates, open)
			if err != nil {
				errs <- err
				return
			}
			_ = conn.Close()
			if chosen.Transport != "relay" {
				errs <- errors.New("expected relay recovery, got " + chosen.Transport)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
}

func TestLinkSwitcherNeverPausesPolicyBlocks(t *testing.T) {
	if IsTransientLinkError(ErrBlocked) {
		t.Fatal("policy block must not be treated as transient")
	}
	if IsTransientLinkError(storage.ErrDenied) {
		t.Fatal("storage denial must not be treated as transient")
	}
	if IsTransientLinkError(context.Canceled) {
		t.Fatal("context cancellation must not be treated as transient")
	}
	if !IsTransientLinkError(errors.New("device not found on this LAN")) {
		t.Fatal("LAN not found must be treated as transient so wake fallback can run")
	}
	if !IsTransientLinkError(errors.New("peer is offline")) {
		t.Fatal("peer offline must be treated as transient")
	}
}

func TestRecoverPeerCoalescesConcurrentWakesAndRespectsNoPushWake(t *testing.T) {
	sw := NewLinkSwitcher(2 * time.Second)
	sw.WakeHold = 5 * time.Second

	var awake atomic.Bool
	var leaderDials atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})

	dial := func(ctx context.Context) (net.Conn, string, error) {
		if !awake.Load() {
			n := leaderDials.Add(1)
			if n == 1 {
				close(started)
				<-release
				awake.Store(true)
			}
		}
		a, b := net.Pipe()
		_ = b.Close()
		return a, "relay", nil
	}

	var wg sync.WaitGroup
	errs := make(chan error, 4)

	// Start leader wake.
	wg.Add(1)
	go func() {
		defer wg.Done()
		c, route, err := sw.RecoverPeer(context.Background(), "poco-1", dial)
		if err != nil {
			errs <- err
			return
		}
		_ = c.Close()
		if route != "relay" {
			errs <- errors.New("unexpected route: " + route)
		}
	}()

	<-started

	// Concurrent callers wait for the leader's wake instead of triggering parallel wakes.
	for range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, _, err := sw.RecoverPeer(context.Background(), "poco-1", dial)
			if err != nil {
				errs <- err
				return
			}
			_ = c.Close()
		}()
	}

	// A NoPushWake caller bypasses RecoverPeer immediately without waiting on release.
	noWakeDone := make(chan struct{})
	go func() {
		defer close(noWakeDone)
		c, route, err := sw.RecoverPeer(NoPushWake(context.Background()), "poco-1", func(context.Context) (net.Conn, string, error) {
			a, b := net.Pipe()
			_ = b.Close()
			return a, "lan", nil
		})
		if err != nil {
			errs <- err
			return
		}
		_ = c.Close()
		if route != "lan" {
			errs <- errors.New("expected lan bypass, got " + route)
		}
	}()
	select {
	case <-noWakeDone:
	case <-time.After(time.Second):
		t.Fatal("WithNoPushWake caller blocked on active RecoverPeer slot")
	}

	close(release)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if got := leaderDials.Load(); got != 1 {
		t.Fatalf("expected 1 wake dial before peer became awake, got %d", got)
	}
}
