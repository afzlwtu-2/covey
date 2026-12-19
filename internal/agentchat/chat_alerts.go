// Per-chat alert subscriptions: the device that started a chat gets its alerts, other devices only after they subscribe to that chat, and any device can remove one.
package agentchat

import (
	"slices"
)

// SelfDevice names this device in a chat's alert list.
const SelfDevice = "self"

// AlertDevices are the devices told about the chat (SelfDevice for this one). A chat that
// never had its list changed alerts the device that started it.
func (i Info) AlertDevices() []string {
	if i.AlertsSet {
		return append([]string(nil), i.AlertsTo...)
	}
	if i.Origin != "" {
		return []string{i.Origin}
	}
	return []string{SelfDevice}
}

// ChatAlertDevice is one device on a chat's alert list, as the API shows it.
type ChatAlertDevice struct {
	Device string `json:"device"` // SelfDevice for the device the chat runs on
	Name   string `json:"name"`
	// You marks the device asking.
	You bool `json:"you,omitempty"`
}

// ChatAlerts lists the devices subscribed to a chat's alerts; asker is the paired device
// asking (empty: this device).
func (m *Manager) ChatAlerts(id, asker string) ([]ChatAlertDevice, error) {
	s, err := m.Get(id)
	if err != nil {
		return nil, err
	}
	return m.alertList(s.Info().AlertDevices(), asker), nil
}

func (m *Manager) alertList(devices []string, asker string) []ChatAlertDevice {
	out := []ChatAlertDevice{}
	for _, d := range devices {
		e := ChatAlertDevice{Device: d}
		if d == SelfDevice {
			if m.DeviceName != nil {
				e.Name = m.DeviceName()
			}
			e.You = asker == ""
		} else {
			if m.PeerName != nil {
				e.Name = m.PeerName(d)
			}
			e.You = asker == d
		}
		if e.Name == "" {
			e.Name = "Unknown device"
		}
		out = append(out, e)
	}
	return out
}

// SetChatAlert subscribes a device to a chat's alerts or removes it. device empty means the
// device asking (asker; empty: this device). Any device may remove any other.
func (m *Manager) SetChatAlert(id, asker, device string, on bool) ([]ChatAlertDevice, error) {
	s, err := m.Get(id)
	if err != nil {
		return nil, err
	}
	if device == "" {
		device = asker
	}
	if device == "" {
		device = SelfDevice
	}
	if device != SelfDevice && m.PeerName != nil && m.PeerName(device) == "" {
		return nil, ErrBadRequest
	}
	change := func(cur []string) []string {
		has := slices.Contains(cur, device)
		switch {
		case on && !has:
			cur = append(cur, device)
		case !on && has:
			cur = slices.DeleteFunc(cur, func(d string) bool { return d == device })
		}
		return append([]string{}, cur...)
	}
	var list []string
	if dir := projectChatDir(s.Info()); !s.quiet && dir != "" {
		_, err := m.editProjectChatPolicy(dir, func(p *projectChatPolicy) {
			cur := s.Info().AlertDevices()
			if p.Alerts != nil {
				cur = slices.Clone(*p.Alerts)
			}
			list = change(cur)
			p.Alerts = &list
		}, func(_ *Session, i *Info) {
			i.AlertsTo, i.AlertsSet = list, true
		})
		if err != nil {
			return nil, err
		}
	} else {
		s.update(func(i *Info) {
			list = change(i.AlertDevices())
			i.AlertsTo, i.AlertsSet = list, true
		})
	}
	return m.alertList(list, asker), nil
}
