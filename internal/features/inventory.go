// Service descriptors and versioned, dependency-checked activation choices for one device.
package features

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Descriptor is one add-on. Role says who uses it: client (this device's UI), host (permitted
// peers), both, local or provider (an agent CLI).
type Descriptor struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Parent string `json:"parent,omitempty"`
	Role   string `json:"role"`
	About  string `json:"about"`
	// Link: it carries connections between devices. Direct LAN is part of Covey.
	Link bool `json:"link,omitempty"`
}

// Catalog lists every add-on. Parents precede children. IDs are persisted and independent of
// UI labels: never rename one.
var Catalog = []Descriptor{
	link("relay", "Relay", "Reach your devices from anywhere through your own relay server, and wake sleeping phones"),
	link("tailnet", "Tailscale", "Reach your devices through your Tailscale network"),
	link("wireguard", "WireGuard", "Reach your devices through a WireGuard tunnel"),
	{ID: "files", Name: "Files", Role: "client", About: "Browse, copy and send files here and on your other devices"},
	{ID: "files.host", Name: "Browse this device", Parent: "files", Role: "host", About: "Devices you allow can open this device's folders"},
	{ID: "files.receive", Name: "Receive files", Parent: "files", Role: "host", About: "Devices you allow can send files here"},
	{ID: "sync", Name: "Folder sync", Parent: "files", Role: "both", About: "Keep folders the same on two devices"},
	{ID: "vaults", Name: "Vaults", Parent: "files", Role: "local", About: "Encrypted folders that open with a password"},
	{ID: "media", Name: "Media streaming", Parent: "files", Role: "client", About: "Play another device's music and videos without copying"},
	{ID: "public", Name: "Public shares", Parent: "files", Role: "host", About: "Share a folder over HTTP or FTP with any device"},
	{ID: "share", Name: "Text Share", Role: "client", About: "Send copied text to your other devices"},
	{ID: "share.receive", Name: "Receive text", Parent: "share", Role: "host", About: "Devices you allow can send text here"},
	{ID: "agents", Name: "Agents", Role: "client", About: "Projects and chats with coding agents on any of your devices"},
	{ID: "agents.host", Name: "Run agents here", Parent: "agents", Role: "host", About: "Chats run on this device with the CLIs installed on it"},
	{ID: "codex", Name: "Codex", Parent: "agents.host", Role: "provider", About: "OpenAI's Codex CLI"},
	{ID: "claude", Name: "Claude Code", Parent: "agents.host", Role: "provider", About: "Anthropic's Claude Code CLI"},
	{ID: "agy", Name: "Antigravity", Parent: "agents.host", Role: "provider", About: "Google's Antigravity CLI"},
	{ID: "qwen", Name: "Qwen Code", Parent: "agents.host", Role: "provider", About: "Qwen Code CLI"},
	{ID: "gemini", Name: "Gemini CLI", Parent: "agents.host", Role: "provider", About: "Google's Gemini CLI"},
	{ID: "opencode", Name: "OpenCode", Parent: "agents.host", Role: "provider", About: "OpenCode CLI"},
	{ID: "acp", Name: "Custom agents", Parent: "agents.host", Role: "provider", About: "Any other CLI that speaks the Agent Client Protocol"},
	{ID: "mcp", Name: "Covey MCP", Role: "local", About: "Coding agents here (any CLI, VS Code, Cursor) can use your devices, browser, files and your other MCP servers"},
	{ID: "monitor", Name: "Monitoring", Role: "client", About: "CPU, memory and GPU use of your devices"},
	{ID: "monitor.host", Name: "Share readings", Parent: "monitor", Role: "host", About: "Devices you allow can see this device's readings"},
	{ID: "terminal", Name: "Remote terminal", Role: "both", About: "Open a shell on your other devices, and let allowed ones open one here"},
	{ID: "desktop", Name: "Remote desktop", Role: "both", About: "See and control another device's screen"},
	{ID: "actions", Name: "Device actions", Role: "both", About: "Ring a device to find it, and approve checks an agent asks for"},
	{ID: "tray", Name: "Tray icon", Role: "local", About: "Covey in the desktop's panel, with quick actions for your devices"},
	{ID: "setup", Name: "Set up over SSH", Role: "client", About: "Install Covey on a Linux computer or server from here"},
	{ID: "backup", Name: "Backup and restore", Role: "local", About: "Save Covey's data to a file and bring it back"},
	{ID: "voice", Name: "Voice", Role: "local", About: "Read answers aloud and type by speaking"},
	{ID: "developer", Name: "Developer tools", Role: "both", About: "Inspect the running app from this or a paired device"},
}

func link(id, name, about string) Descriptor {
	return Descriptor{ID: id, Name: name, Role: "both", About: about, Link: true}
}

// CatalogFor lists the add-ons that exist on this operating system.
func CatalogFor(goos string) []Descriptor {
	return slices.DeleteFunc(slices.Clone(Catalog), func(d Descriptor) bool { return d.ID == "tray" && goos != "linux" })
}

// recommends lists what comes along when an add-on is turned on; the owner can turn it off again.
var recommends = map[string][]string{"agents": {"mcp"}}

// WithRecommended adds to ids what comes along the first time the owner turns them on.
func (v Inventory) WithRecommended(ids []string) []string {
	out := slices.Clone(ids)
	for _, id := range ids {
		for d, ok := Find(id); ok; d, ok = Find(d.Parent) {
			for _, r := range recommends[d.ID] {
				if !v.Has(d.ID) && !v.Has(r) && !slices.Contains(out, r) {
					out = append(out, r)
				}
			}
		}
	}
	return out
}

type Inventory struct {
	Version  int      `json:"version"`
	Revision uint64   `json:"revision"`
	Enabled  []string `json:"enabled"`
}

// optIn lists add-ons that did not exist before the inventory, so an upgrade leaves them off.
var optIn = []string{"monitor", "monitor.host"}

// Default is an empty device, or (full) everything an installation had before add-ons existed.
func Default(full bool) Inventory {
	v := Inventory{Version: 1, Revision: 1, Enabled: []string{}}
	if full {
		for _, d := range Catalog {
			if !slices.Contains(optIn, d.ID) {
				v.Enabled = append(v.Enabled, d.ID)
			}
		}
	}
	return v
}
func (v Inventory) Has(id string) bool { return slices.Contains(v.Enabled, id) }

// order sorts IDs as the catalog lists them, unknown ones last.
func order(id string) int {
	if i := slices.IndexFunc(Catalog, func(d Descriptor) bool { return d.ID == id }); i >= 0 {
		return i
	}
	return len(Catalog)
}

func Find(id string) (Descriptor, bool) {
	for _, d := range Catalog {
		if d.ID == id {
			return d, true
		}
	}
	return Descriptor{}, false
}
func ValidateCatalog(ds []Descriptor) error {
	seen := map[string]bool{"": true}
	for _, d := range ds {
		if seen[d.ID] || !seen[d.Parent] || d.Name == "" || strings.ContainsAny(d.ID, " /\\") {
			return fmt.Errorf("invalid module or dependency order: %s", d.ID)
		}
		seen[d.ID] = true
	}
	return nil
}

// Validate refuses unreadable inventories. IDs from a newer Covey are kept but stay inactive,
// so going back a version loses no choice.
func (v Inventory) Validate() error {
	if v.Version != 1 || v.Revision == 0 || v.Enabled == nil {
		return errors.New("unsupported service inventory")
	}
	seen := map[string]bool{}
	for _, id := range v.Enabled {
		d, known := Find(id)
		if id == "" || seen[id] || known && d.Parent != "" && !v.Has(d.Parent) {
			return fmt.Errorf("invalid service choice: %s", id)
		}
		seen[id] = true
	}
	return nil
}

// Change validates a complete group of choices before it can replace the current set.
func (v Inventory) Change(ids []string, on bool) (Inventory, error) {
	if err := v.Validate(); err != nil {
		return v, err
	}
	out := v
	out.Enabled = slices.Clone(v.Enabled)
	for _, id := range ids {
		d, ok := Find(id)
		if !ok {
			return v, errors.New("unknown service")
		}
		out.Enabled = slices.DeleteFunc(out.Enabled, func(k string) bool { return k == id })
		if on {
			for {
				if !out.Has(d.ID) {
					out.Enabled = append(out.Enabled, d.ID)
				}
				if d.Parent == "" {
					break
				}
				d, _ = Find(d.Parent)
			}
		}
	}
	if err := out.Validate(); err != nil {
		return v, errors.New("turn off dependent add-ons first")
	}
	out.Revision++
	slices.SortStableFunc(out.Enabled, func(a, b string) int { return order(a) - order(b) })
	return out, out.Validate()
}
