//go:build !linux

// Other systems have no metered-network source yet: every network counts as metered.
package metered

func networkFromState(string) Network { return Network{Source: "unknown", Metered: true} }
