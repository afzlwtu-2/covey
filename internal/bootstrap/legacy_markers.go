package bootstrap

import "strings"

// TEMPORARY MIGRATION (added in 0.0.8): remove in 0.0.9, once every install has run it.
//
// Files that Covey manages in Termux carry a marker comment. Installs from before the
// rename wrote the same markers under the app's former name, so those files are still
// recognised as Covey's own (and updated) rather than treated as hand-written.
var legacyMarkerNames = strings.NewReplacer("COVEY", "DEVICEBRIDGE", "Covey", "DeviceBridge")

// legacyMarker is marker as the former name wrote it.
func legacyMarker(marker string) string { return legacyMarkerNames.Replace(marker) }

// managedPrefix reports whether s starts with marker or its pre-rename form.
func managedPrefix(s, marker string) bool {
	return strings.HasPrefix(s, marker) || strings.HasPrefix(s, legacyMarker(marker))
}

// managedContains reports whether s contains marker or its pre-rename form.
func managedContains(s, marker string) bool {
	return strings.Contains(s, marker) || strings.Contains(s, legacyMarker(marker))
}
