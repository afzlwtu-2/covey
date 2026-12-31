//go:build (!linux || android) && (!slim || actions || agents || mcp)

// Desktop notifications are Linux-only; Android shows alerts and rings from the app (AgentAlerts.kt, DeviceRing.kt).
package main

import (
	"covey/internal/alerts"
	"covey/internal/ring"
)

func desktopAlert(string, alerts.Alert) {}

func desktopRing(ring.Event) {}

func desktopChimeOnce(string) {}

var desktopChimeAsync = func(string, int, func()) {}
