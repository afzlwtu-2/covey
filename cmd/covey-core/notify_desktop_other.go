//go:build !linux || android

package main

import "devicebridge/internal/server"

// On Android the app posts alerts from the inbox; other systems have no desktop notifier here.
func desktopNotify(server.Notification) {}
