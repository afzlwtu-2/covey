//go:build !slim || monitor

// Serves this device's CPU, memory and GPU readings to paired devices the owner allows.
package server

import (
	"context"
	"covey/internal/features"
	"covey/internal/sysstats"
	"covey/protocol"
	"net/http"
	"sync"
)

func init() {
	programParts["monitor"] = programPart{
		routes: func(s *Server, mux *http.ServeMux) {
			sampler := sync.OnceValue(func() *sysstats.Sampler { return sysstats.New(s.StateDir) })
			mux.HandleFunc("GET /v1/monitor", func(w http.ResponseWriter, r *http.Request) {
				if allowed, err := s.Store.MonitorAccess(peerID(r), nil); err != nil || !allowed {
					fail(w, 403, "monitor_access_denied")
					return
				}
				w.Header().Set("X-Covey-Version", "1")
				sampler().ServeHTTP(w, r)
			})
		},
		features: func(_ context.Context, _ *Server, on features.Inventory) []string {
			if on.Has("monitor.host") {
				return []string{protocol.MonitorFeature}
			}
			return nil
		},
	}
}
