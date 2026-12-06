package platform

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"covey/protocol"
)

// Battery returns the local device's battery, when the platform reports one.
func Battery(stateDir string) *protocol.BatteryStatus {
	switch runtime.GOOS {
	case "android":
		// The app writes Android's battery broadcast to its private state directory.
		raw, err := os.ReadFile(filepath.Join(stateDir, "battery.json"))
		var status *protocol.BatteryStatus
		if err == nil && json.Unmarshal(raw, &status) == nil && status != nil &&
			status.Percent >= 0 && status.Percent <= 100 {
			return status
		}
	case "linux":
		return linuxBattery("/sys/class/power_supply")
	}
	return nil
}

func linuxBattery(root string) *protocol.BatteryStatus {
	supplies, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	total, count := 0, 0
	charging, plugged := false, false
	for _, supply := range supplies {
		dir := filepath.Join(root, supply.Name())
		read := func(name string) string {
			raw, _ := os.ReadFile(filepath.Join(dir, name))
			return strings.TrimSpace(string(raw))
		}
		if read("scope") == "Device" {
			continue
		}
		switch read("type") {
		case "Mains", "USB", "USB_C", "USB_PD", "Wireless":
			// An adapter that is online powers the machine even when its
			// battery is full or a charge limit holds it.
			plugged = plugged || read("online") == "1"
			continue
		case "Battery":
		default:
			continue
		}
		if read("present") == "0" {
			continue
		}
		level, err := strconv.Atoi(read("capacity"))
		if err != nil || level < 0 || level > 100 {
			continue
		}
		total += level
		count++
		status := read("status")
		charging = charging || status == "Charging"
		plugged = plugged || status == "Charging" || status == "Full" || status == "Not charging"
	}
	if count == 0 {
		return nil
	}
	return &protocol.BatteryStatus{Percent: (total + count/2) / count, Charging: charging, Plugged: plugged || charging}
}
