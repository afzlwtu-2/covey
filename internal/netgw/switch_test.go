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
}
