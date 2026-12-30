// Which routes the owner's Network settings allow.
package main

import "covey/internal/netgw"

func networkAllowsTransport(policy map[string]bool, transportName string) bool {
	return netgw.AllowsTransport(policy, transportName)
}
