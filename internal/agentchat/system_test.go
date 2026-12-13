// Tests that `GET /v1/chat/system` serves this device's CPU, RAM and GPU readout with the agreed keys.
package agentchat

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"runtime"
	"testing"
)

func TestSystemStatsRoute(t *testing.T) {
	m, _ := newTestManager(t)
	h := m.Handler()
	r := httptest.NewRequest(http.MethodGet, Prefix+"/system?need=cpu,ram,gpu", nil)
	r.Header.Set(PeerHeader, "phone") // paired devices read it through the same mux
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"cpu_available", "cpu_percent", "cpu_source", "ram_available", "ram_percent",
		"ram_used_gb", "ram_total_gb", "gpu_available", "gpu_percent", "gpu_source", "rooted", "shizuku"} {
		if _, ok := out[k]; !ok {
			t.Errorf("missing %s in %s", k, w.Body.String())
		}
	}
	if runtime.GOOS == "linux" && out["ram_available"] != true {
		t.Fatalf("no RAM on Linux: %s", w.Body.String())
	}
	if m.SystemStats() != m.SystemStats() {
		t.Fatal("one sampler per manager")
	}
}
