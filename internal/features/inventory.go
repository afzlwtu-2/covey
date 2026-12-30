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
}

// Catalog lists every add-on. Parents precede children. IDs are persisted and independent of
// UI labels: never rename one.
var Catalog = []Descriptor{
	{"files", "Files", "", "client", "Browse, copy and send files here and on your other devices"},
	{"files.host", "Browse this device", "files", "host", "Devices you allow can open this device's folders"},
	{"files.receive", "Receive files", "files", "host", "Devices you allow can send files here"},
	{"sync", "Folder sync", "files", "both", "Keep folders the same on two devices"},
	{"vaults", "Vaults", "files", "local", "Encrypted folders that open with a password"},
	{"media", "Media streaming", "files", "client", "Play another device's music and videos without copying"},
	{"public", "Public shares", "files", "host", "Share a folder over HTTP or FTP with any device"},
	{"share", "Text Share", "", "client", "Send copied text to your other devices"},
	{"share.receive", "Receive text", "share", "host", "Devices you allow can send text here"},
	{"agents", "Agents", "", "client", "Projects and chats with coding agents on any of your devices"},
	{"agents.host", "Run agents here", "agents", "host", "Chats run on this device with the CLIs installed on it"},
	{"codex", "Codex", "agents.host", "provider", "OpenAI's Codex CLI"},
	{"claude", "Claude Code", "agents.host", "provider", "Anthropic's Claude Code CLI"},
	{"agy", "Antigravity", "agents.host", "provider", "Google's Antigravity CLI"},
	{"qwen", "Qwen Code", "agents.host", "provider", "Qwen Code CLI"},
	{"gemini", "Gemini CLI", "agents.host", "provider", "Google's Gemini CLI"},
	{"opencode", "OpenCode", "agents.host", "provider", "OpenCode CLI"},
	{"acp", "Custom agents", "agents.host", "provider", "Any other CLI that speaks the Agent Client Protocol"},
	{"monitor", "Monitoring", "", "client", "CPU, memory and GPU use of your devices"},
	{"monitor.host", "Share readings", "monitor", "host", "Devices you allow can see this device's readings"},
	{"terminal", "Remote terminal", "", "both", "Open a shell on your other devices, and let allowed ones open one here"},
	{"desktop", "Remote desktop", "", "both", "See and control another device's screen"},
	{"actions", "Device actions", "", "both", "Ring a device to find it, and approve checks an agent asks for"},
	{"tray", "Tray icon", "", "local", "Covey in the desktop's panel, with quick actions for your devices"},
	{"setup", "Set up over SSH", "", "client", "Install Covey on a Linux computer or server from here"},
	{"backup", "Backup and restore", "", "local", "Save Covey's data to a file and bring it back"},
	{"voice", "Voice", "", "local", "Read answers aloud and type by speaking"},
	{"developer", "Developer tools", "", "both", "Inspect the running app from this or a paired device"},
}

// CatalogFor lists the add-ons that exist on this operating system.
func CatalogFor(goos string) []Descriptor {
	return slices.DeleteFunc(slices.Clone(Catalog), func(d Descriptor) bool { return d.ID == "tray" && goos != "linux" })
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
