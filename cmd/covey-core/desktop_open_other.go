//go:build (!linux || android) && (!slim || agents || mcp)

// Android shows an agent's page in the chat's own browser pane, so the agent opens nothing itself.
package main

import "context"

func desktopOpener() func(context.Context, string) error { return nil }
