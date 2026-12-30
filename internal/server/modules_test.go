// Verifies that omitted services have neither peer routes nor advertised capabilities.
package server

import (
	"covey/internal/synccontrol"
	"covey/protocol"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

func TestOptionalModuleDiscoveryMatchesRoutes(t *testing.T) {
	for _, text := range []bool{false, true} {
		for _, sync := range []bool{false, true} {
			s := &Server{DisableTextShare: !text}
			if sync {
				s.Sync = &synccontrol.Manager{}
			}
			mux := http.NewServeMux()
			ids := s.registerModules(mux)
			for _, tc := range []struct {
				method, path, id string
				want             bool
			}{
				{"GET", "/v1/files/roots", "remote-files-v1", true},
				{"POST", "/v1/share/text", protocol.TextShareFeature, text},
				{"POST", "/v1/sync/control", protocol.SyncControlFeature, sync},
			} {
				_, pattern := mux.Handler(httptest.NewRequest(tc.method, tc.path, nil))
				if (pattern != "") != tc.want || slices.Contains(ids, tc.id) != tc.want {
					t.Fatalf("text=%v sync=%v: %s pattern %q, capabilities %v", text, sync, tc.id, pattern, ids)
				}
			}
		}
	}
}
