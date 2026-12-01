//go:build !linux || android

package remotedesk

// HelperMain handles privileged helper subcommands; none exist here.
func HelperMain(args []string) (bool, error) { return false, nil }
