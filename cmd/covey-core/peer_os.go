// Remembers each paired device's operating system (from its /v1/device) for a while, so a chat can say which kind of device operates it.
package main

import (
	"context"
	"net/http"
	"sync"
	"time"

	"covey/protocol"
)

// peerOSCache asks a paired device for its OS at most every ten minutes.
func peerOSCache(dial alertPeerDialer) func(peer string) string {
	type entry struct {
		os string
		at time.Time
	}
	var mu sync.Mutex
	cache := map[string]entry{}
	return func(peer string) string {
		mu.Lock()
		e, ok := cache[peer]
		mu.Unlock()
		if ok && time.Since(e.at) < 10*time.Minute {
			return e.os
		}
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var device protocol.Device
		if err := peerJSON(ctx, dial, peer, http.MethodGet, "/v1/device", nil, &device); err == nil && device.Capabilities != nil {
			e.os = device.Capabilities.OS
		}
		e.at = time.Now()
		mu.Lock()
		cache[peer] = e
		mu.Unlock()
		return e.os
	}
}
