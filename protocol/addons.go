// Signed offline packages a paired device can hand on, and the monitoring feature name.
package protocol

const (
	// AddonPackagesPath lists the packages installed on a device; one ID below it downloads that signed file.
	AddonPackagesPath = "/v1/addons/packages"
	// AddonPackagesFeature is advertised while a device has packages to hand on.
	AddonPackagesFeature = "addon-packages-v1"
	// MonitorFeature is advertised while a device shares its readings with devices it allows.
	MonitorFeature = "monitor-v1"
	// ServerAddonsPath reads (GET) and changes (POST) a Server Agent's services. Only devices it
	// allows Terminal and commands may use it.
	ServerAddonsPath = "/v1/addons/server"
	// ServerAddonsFeature is advertised by a Server Agent that adds and removes services with the
	// owner's devices.
	ServerAddonsFeature = "server-addons-v1"
)

// AddonPackage describes one signed package. The receiver trusts only the signature.
type AddonPackage struct {
	ID      string `json:"id"`
	Version string `json:"version"`
	Bytes   int64  `json:"bytes"`
}

type AddonPackages struct {
	Packages []AddonPackage `json:"packages"`
}

// ServerAddonsRequest changes a server's services. Wants is the calling device's complete list of
// add-ons that need a server part (nil: unchanged). On and Off are the owner's own choices.
type ServerAddonsRequest struct {
	Wants *[]string `json:"wants,omitempty"`
	On    []string  `json:"on,omitempty"`
	Off   []string  `json:"off,omitempty"`
}

// ServerAddon is one service a server can run. UsedBy names the paired devices whose add-on needs it.
type ServerAddon struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	About  string   `json:"about"`
	On     bool     `json:"on"`
	UsedBy []string `json:"used_by"`
}

type ServerAddons struct {
	Addons []ServerAddon `json:"addons"`
}
