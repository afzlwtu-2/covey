//go:build !linux || android

// Desktop notifications are Linux-only; Android shows alerts from the app (AgentAlerts.kt).
package main

import "covey/internal/alerts"

func desktopAlert(alerts.Alert) {}
