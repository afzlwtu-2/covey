// Notices a CLI that updated itself outside Covey (its program changed while Covey ran no update), records it with Covey's own update steps in a short activity list, and raises an alert when it happened on a metered network.
package toolupdate

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Event is one line of the updates activity: what changed, when, and whether the owner
// should look (Alert: a download on a metered network that Covey did not start).
type Event struct {
	At      int64  `json:"at"`
	Tool    string `json:"tool,omitempty"`
	Kind    string `json:"kind"` // self_updated, updated, failed, started
	Text    string `json:"text"`
	Metered bool   `json:"metered,omitempty"`
	Alert   bool   `json:"alert,omitempty"`
}

// maxEvents keeps the activity short; older lines are in Git-less history nowhere else.
const maxEvents = 40

// addEvent records an event (newest last) and saves the status.
func (m *Manager) addEvent(e Event) {
	if e.At == 0 {
		e.At = time.Now().Unix()
	}
	m.mu.Lock()
	m.status.Events = append(m.status.Events, e)
	if n := len(m.status.Events); n > maxEvents {
		m.status.Events = append([]Event(nil), m.status.Events[n-maxEvents:]...)
	}
	m.mu.Unlock()
	m.save()
}

// SeeEvents marks every alert as seen (the owner opened the activity).
func (m *Manager) SeeEvents() {
	m.mu.Lock()
	m.status.SeenAt = time.Now().Unix()
	m.mu.Unlock()
	m.save()
}

// fileSig is what changes when a tool's program is replaced: the program's size and time,
// and for native installs the versions folder's time (a new version lands beside the old).
func fileSig(t ToolStatus) string {
	if t.Path == "" {
		return ""
	}
	st, err := os.Stat(t.Path)
	if err != nil {
		return ""
	}
	sig := fmt.Sprintf("%d:%d", st.Size(), st.ModTime().UnixNano())
	if t.Kind == KindNative {
		if d, err := os.Stat(filepath.Dir(t.Path)); err == nil {
			sig += fmt.Sprintf(":%d", d.ModTime().UnixNano())
		}
	}
	return sig
}

// rebaseline remembers every tool's program as it is now (after a check or Covey's update).
func (m *Manager) rebaseline() {
	m.mu.Lock()
	tools := append([]ToolStatus(nil), m.status.Tools...)
	m.mu.Unlock()
	sigs := map[string]string{}
	for _, t := range tools {
		if s := fileSig(t); s != "" {
			sigs[t.ID] = s
		}
	}
	m.mu.Lock()
	m.status.Sigs = sigs
	m.mu.Unlock()
}

// watchSelfUpdates compares each tool's program with the last one Covey saw. A change while
// Covey ran no update is a self-update: the versions are read again and it is recorded, as an
// alert when the network costs data. Cheap (a stat per tool); runs every few minutes.
func (m *Manager) watchSelfUpdates(ctx context.Context) {
	m.mu.Lock()
	if m.running != "" {
		m.mu.Unlock()
		return
	}
	tools := append([]ToolStatus(nil), m.status.Tools...)
	sigs := m.status.Sigs
	m.mu.Unlock()
	if sigs == nil {
		m.rebaseline()
		m.save()
		return
	}
	var changed []ToolStatus
	for _, t := range tools {
		now := fileSig(t)
		if old, ok := sigs[t.ID]; ok && now != "" && old != now {
			changed = append(changed, t)
		}
	}
	if len(changed) == 0 {
		return
	}
	n := m.network()
	metered := n.Online && !n.Free(m.Settings().FreeWiFi)
	m.Check(ctx) // reads the new versions and re-baselines
	after := map[string]ToolStatus{}
	for _, t := range m.Status().Tools {
		after[t.ID] = t
	}
	for _, t := range changed {
		to := after[t.ID].Installed
		text := t.Name + " updated itself"
		if to != "" && to != t.Installed {
			text += " (" + t.Installed + " → " + to + ")"
		} else {
			text += " (its program changed)"
		}
		if metered {
			text += " on " + n.Why(m.Settings().FreeWiFi)
		}
		m.addEvent(Event{Tool: t.ID, Kind: "self_updated", Text: text, Metered: metered, Alert: metered})
	}
}
