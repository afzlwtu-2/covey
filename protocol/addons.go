// Signed offline packages a paired device can hand on, and the monitoring feature name.
package protocol

const (
	// AddonPackagesPath lists the packages installed on a device; one ID below it downloads that signed file.
	AddonPackagesPath = "/v1/addons/packages"
	// AddonPackagesFeature is advertised while a device has packages to hand on.
	AddonPackagesFeature = "addon-packages-v1"
	// MonitorFeature is advertised while a device shares its readings with devices it allows.
	MonitorFeature = "monitor-v1"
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
