//go:build !slim || files

package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"time"

	"covey/internal/transfer"
	"covey/internal/transport"
	"covey/internal/transport/tailnet"
)

type pullPolicy struct{ snapshot string }

func (p pullPolicy) allowTailnet() (string, error) {
	var policy struct {
		Handle string `json:"tailnet_handle"`
	}
	data, err := os.ReadFile(p.snapshot)
	if err != nil || json.Unmarshal(data, &policy) != nil || policy.Handle == "" {
		return "", transfer.ErrRouteChanged
	}
	return policy.Handle, nil
}

func (p pullPolicy) bind(provider transport.Provider) error {
	if p.snapshot == "" {
		return nil
	}
	appNode, ok := provider.(*tailnet.Provider)
	if !ok {
		return errors.New("download requires the app-private Tailscale network")
	}
	appNode.PullNetwork = p.allowTailnet
	return nil
}

// guard checks policy while an overlay stream is active so network changes
// cancel the stream cleanly. New dials also pin the network handle at the
// sidecar, so a route change cannot race the next download.
func (p pullPolicy) guard(parent context.Context) (context.Context, func(), error) {
	handle, err := p.allowTailnet()
	if err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithCancelCause(parent)
	go func() {
		tick := time.NewTicker(250 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				current, err := p.allowTailnet()
				if err != nil {
					cancel(err)
					return
				}
				if handle != current {
					cancel(transfer.ErrRouteChanged)
					return
				}
			}
		}
	}()
	return ctx, func() { cancel(nil) }, nil
}

func (p pullPolicy) wait(ctx context.Context, report func(transfer.RecoveryEvent)) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	waiting := false
	for {
		_, err := p.allowTailnet()
		if err == nil {
			if waiting {
				report(transfer.RecoveryEvent{State: "resuming", Transport: "tailnet"})
			}
			return nil
		}
		if !waiting {
			report(transfer.RecoveryEvent{State: "waiting", Transport: "tailnet"})
			waiting = true
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}
