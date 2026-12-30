// The part a Server Agent runs for a device's add-on: which ones exist, and adding or removing them with the services they need.
package features

import "slices"

// ServerPart is a service a Server Agent can run for the add-on For on the owner's devices.
// ID is the server's own add-on.
type ServerPart struct {
	ID    string
	For   string
	Name  string
	About string
}

// ServerParts lists them. Add-ons without one (vaults, voice, a screen to view) need nothing on a server.
var ServerParts = []ServerPart{
	{"relay", "relay", "Relay", "This server is reached through your relay"},
	{"tailnet", "tailnet", "Tailscale", "This server is reached through Tailscale"},
	{"wireguard", "wireguard", "WireGuard", "This server is reached through WireGuard"},
	{"files.host", "files", "Browse files", "Devices you allow can open this server's folders"},
	{"files.receive", "files", "Receive files", "Devices you allow can send files to this server"},
	{"sync", "sync", "Folder sync", "Keep a folder the same here and on a device"},
	{"agents.host", "agents", "Agent sign-ins and projects", "Keeps and lends your agent sign-ins and shares projects. No agent runs on the server"},
	{"monitor.host", "monitor", "Readings", "Devices you allow can see CPU, memory and GPU use"},
	{"terminal", "terminal", "Terminal", "Devices you allow can open a shell here"},
	{"developer", "developer", "Developer tools", "Inspect this server's Covey from a paired device"},
}

// NeedServer keeps the add-ons that have a server part, in catalog order.
func NeedServer(enabled []string) []string {
	out := []string{}
	for _, d := range Catalog {
		if slices.Contains(enabled, d.ID) && slices.ContainsFunc(ServerParts, func(p ServerPart) bool { return p.For == d.ID }) {
			out = append(out, d.ID)
		}
	}
	return out
}

// PartsFor lists the server parts of these device add-ons.
func PartsFor(wants []string) []string {
	out := []string{}
	for _, p := range ServerParts {
		if slices.Contains(wants, p.For) {
			out = append(out, p.ID)
		}
	}
	return out
}

func isServerPart(id string) bool {
	return slices.ContainsFunc(ServerParts, func(p ServerPart) bool { return p.ID == id })
}

func (v Inventory) hasChild(id string) bool {
	return slices.ContainsFunc(Catalog, func(d Descriptor) bool { return d.Parent == id && v.Has(d.ID) })
}

// ChangeServerParts turns server parts on, then off. Off also takes what depends on a part, and
// the main add-on that was on only to carry it. The revision moves once, and only for a change.
func (v Inventory) ChangeServerParts(on, off []string) (Inventory, error) {
	out := v
	if missing := slices.DeleteFunc(slices.Clone(on), v.Has); len(missing) > 0 {
		next, err := out.Change(missing, true)
		if err != nil {
			return v, err
		}
		out = next
	}
	var drop []string
	for _, d := range Catalog { // parents precede children
		if out.Has(d.ID) && (slices.Contains(off, d.ID) || slices.Contains(drop, d.Parent)) {
			drop = append(drop, d.ID)
		}
	}
	if len(drop) > 0 {
		next, err := out.Change(drop, false)
		if err != nil {
			return v, err
		}
		out = next
		for _, id := range drop {
			for d, _ := Find(id); d.Parent != ""; {
				d, _ = Find(d.Parent)
				if !out.Has(d.ID) || isServerPart(d.ID) || out.hasChild(d.ID) {
					break
				}
				if out, err = out.Change([]string{d.ID}, false); err != nil {
					return v, err
				}
			}
		}
	}
	if out.Revision != v.Revision {
		out.Revision = v.Revision + 1
	}
	return out, nil
}
