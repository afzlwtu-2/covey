// Tests each sign-in's own model list: asked once for everyone who wants it, kept for a day, asked again after a CLI update, and never lost when the agent does not answer.
package agentchat

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func modelIDs(k KnownModels) []string {
	var out []string
	for _, o := range k.Models {
		out = append(out, o.ID)
	}
	return out
}

func TestEachSignInHasItsOwnModels(t *testing.T) {
	m, state := newTestManager(t)
	log := filepath.Join(t.TempDir(), "log")
	asked := func() int {
		b, _ := os.ReadFile(log)
		return strings.Count(string(b), "asked")
	}
	// "codex" answers as a paid plan; the free one's list from a chat is another sign-in's.
	var prov []Provider
	b, _ := os.ReadFile(CustomProvidersFile(state))
	_ = json.Unmarshal(b, &prov)
	for i := range prov {
		if prov[i].ID == "codex" {
			prov[i].Env["FAKE_MODELS_LOG"] = log
		}
	}
	b, _ = json.Marshal(prov)
	_ = os.WriteFile(CustomProvidersFile(state), b, 0o600)
	m = NewManager(state, m.Launcher)
	m.rememberModels(Info{Provider: "codex", Account: "free", Model: "gpt-free", Models: []Option{{ID: "gpt-free"}}})

	// Many ask at once: the agent is asked once.
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			k, err := m.ModelsOf(context.Background(), "codex", "")
			if err != nil || !slices.Equal(modelIDs(k), []string{"gpt-plus", "gpt-x"}) || k.Model != "gpt-plus" || k.Effort != "high" {
				t.Errorf("%v %+v", err, k)
			}
		})
	}
	wg.Wait()
	if asked() != 1 {
		t.Fatalf("asked %d times", asked())
	}
	if free := m.Known()["codex/free"]; !slices.Equal(modelIDs(free), []string{"gpt-free"}) {
		t.Fatalf("the other sign-in's list changed: %+v", free)
	}
	// What a chat used last stays the profile's choice when the list is read again.
	m.rememberModels(Info{Provider: "codex", Model: "gpt-x", Effort: "low", Models: m.Known()["codex"].Models})
	old := func(change func(*KnownModels)) {
		knownMu.Lock()
		defer knownMu.Unlock()
		all := m.readKnown()
		k := all["codex"]
		change(&k)
		all["codex"] = k
		m.writeKnown(all)
	}
	old(func(k *KnownModels) { k.Read = time.Now().Add(-25 * time.Hour).UnixMilli() })
	if k, err := m.ModelsOf(context.Background(), "codex", ""); err != nil || k.Model != "gpt-x" || asked() != 2 {
		t.Fatalf("a day later: %v %+v, asked %d", err, k, asked())
	}
	old(func(k *KnownModels) { k.Stamp = "an earlier CLI" })
	if _, err := m.ModelsOf(context.Background(), "codex", ""); err != nil || asked() != 3 {
		t.Fatalf("after an update: %v, asked %d", err, asked())
	}
	// Over the API, as New chat asks.
	w := httptest.NewRecorder()
	m.Handler().ServeHTTP(w, httptest.NewRequest("GET", Prefix+"/models?provider=codex", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "gpt-plus") || asked() != 3 {
		t.Fatalf("%d %s, asked %d", w.Code, w.Body, asked())
	}
	// An agent that does not answer leaves the earlier list; without one it is an error.
	_ = os.WriteFile(log+".broken", nil, 0o600)
	old(func(k *KnownModels) { k.Read = 0 })
	if k, err := m.ModelsOf(context.Background(), "codex", ""); err != nil || len(k.Models) != 2 {
		t.Fatalf("no answer: %v %+v", err, k)
	}
	old(func(k *KnownModels) { *k = KnownModels{} })
	if _, err := m.ModelsOf(context.Background(), "codex", ""); err == nil {
		t.Fatal("no list and no answer is no error")
	}
	for _, p := range []string{"claude", "fake-acp"} {
		if k, err := m.ModelsOf(context.Background(), p, ""); err != nil || len(k.Models) == 0 {
			t.Errorf("%s: %v %+v", p, err, k)
		}
	}
}
