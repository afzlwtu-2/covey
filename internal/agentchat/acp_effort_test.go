// Tests that an ACP agent's efforts belong to the model that offered them, not to every model.
package agentchat

import (
	"encoding/json"
	"reflect"
	"testing"
)

func acpOptions(t *testing.T, model string, efforts ...string) acpSessionResult {
	t.Helper()
	opts := []map[string]any{{
		"id": "model", "category": "model", "currentValue": model,
		"options": []map[string]string{{"value": "fast", "name": "Fast"}, {"value": "deep", "name": "Deep"}},
	}}
	if len(efforts) > 0 {
		var levels []map[string]string
		for _, e := range efforts {
			levels = append(levels, map[string]string{"value": e, "name": e})
		}
		opts = append(opts, map[string]any{"id": "effort", "category": "thought_level", "currentValue": efforts[0], "options": levels})
	}
	raw, _ := json.Marshal(map[string]any{"configOptions": opts})
	var res acpSessionResult
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatal(err)
	}
	return res
}

func TestACPEffortsBelongToTheirModel(t *testing.T) {
	d := &acpDriver{p: Provider{ID: "agy"}}
	var i Info
	d.applyOptions(&i, acpOptions(t, "deep", "low", "high", "max"))
	if got := efforts(i, "deep"); !reflect.DeepEqual(got, []string{"low", "high", "max"}) {
		t.Fatalf("deep = %v", got)
	}
	if got := efforts(i, "fast"); got != nil {
		t.Fatalf("fast must not borrow deep's efforts: %v", got)
	}
	// Switching to a model without efforts keeps deep's for later.
	d.applyOptions(&i, acpOptions(t, "fast"))
	if got := efforts(i, "fast"); got != nil {
		t.Fatalf("fast = %v", got)
	}
	if got := efforts(i, "deep"); !reflect.DeepEqual(got, []string{"low", "high", "max"}) {
		t.Fatalf("deep after switch = %v", got)
	}
}

func efforts(i Info, id string) []string {
	for _, m := range i.Models {
		if m.ID == id {
			return m.Efforts
		}
	}
	return []string{"missing"}
}
