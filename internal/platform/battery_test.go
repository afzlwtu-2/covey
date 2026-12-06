package platform

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLinuxBatteryOnlyReportsPresentSystemBatteries(t *testing.T) {
	root := t.TempDir()
	supply := func(name string, fields map[string]string) {
		t.Helper()
		dir := filepath.Join(root, name)
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for field, value := range fields {
			if err := os.WriteFile(filepath.Join(dir, field), []byte(value+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	supply("AC", map[string]string{"type": "Mains", "capacity": "100"})
	supply("hid-battery", map[string]string{"type": "Battery", "scope": "Device", "capacity": "45"})
	supply("BAT1", map[string]string{"type": "Battery", "present": "0", "capacity": "90"})
	if got := linuxBattery(root); got != nil {
		t.Fatalf("machine without battery reported %+v", got)
	}
	supply("BAT0", map[string]string{"type": "Battery", "present": "1", "capacity": "0", "status": "Charging"})
	if got := linuxBattery(root); got == nil || got.Percent != 0 || !got.Charging || !got.Plugged {
		t.Fatalf("empty, charging battery reported %+v", got)
	}
}

func TestLinuxBatteryReportsAdapterWithoutCharging(t *testing.T) {
	root := t.TempDir()
	supply := func(name string, fields map[string]string) {
		t.Helper()
		dir := filepath.Join(root, name)
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for field, value := range fields {
			if err := os.WriteFile(filepath.Join(dir, field), []byte(value+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	supply("BAT0", map[string]string{"type": "Battery", "present": "1", "capacity": "80", "status": "Discharging"})
	if got := linuxBattery(root); got == nil || got.Charging || got.Plugged {
		t.Fatalf("battery on its own reported %+v", got)
	}
	supply("ACAD", map[string]string{"type": "Mains", "online": "1"})
	if got := linuxBattery(root); got == nil || got.Percent != 80 || got.Charging || !got.Plugged {
		t.Fatalf("battery held by a charge limit reported %+v", got)
	}
	if err := os.WriteFile(filepath.Join(root, "ACAD", "online"), []byte("0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "BAT0", "status"), []byte("Full\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := linuxBattery(root); got == nil || got.Charging || !got.Plugged {
		t.Fatalf("full battery reported %+v", got)
	}
}
