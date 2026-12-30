// Package appicon holds the Covey icon that Linux launchers and the tray show.
package appicon

import _ "embed"

// PNG is the icon at 192×192.
//
//go:embed covey.png
var PNG []byte
