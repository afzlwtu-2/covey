package protocol

import (
	"os"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"time"
)

// AppVersion is the DeviceBridge release these binaries belong to. Builds set
// it with -ldflags "-X devicebridge/protocol.AppVersion=1.0.12".
var AppVersion = "dev"

// AppUpdateFeature means the device serves its installed Android package at
// UpdatePackagePath so that a paired phone can update from it.
const (
	AppUpdateFeature  = "app-update-v1"
	UpdatePackagePath = "/v1/update/package"
	UpdateOfferPath   = "/v1/update/offer"
)

// Software describes what a device runs, for version display and upgrades.
type Software struct {
	// App is the installed app version (Android package versionName); empty
	// where the agent runs without the app, as with a Linux service.
	App     string `json:"app,omitempty"`
	AppCode int64  `json:"app_code,omitempty"`
	// Core is the release the Go binaries were built for ("dev" for local
	// builds); Revision and BuiltAt identify the exact build.
	Core     string   `json:"core"`
	Revision string   `json:"revision,omitempty"`
	BuiltAt  int64    `json:"built_at,omitempty"`
	Modified bool     `json:"modified,omitempty"`
	OS       string   `json:"os"`
	Arch     string   `json:"arch"`
	ABIs     []string `json:"abis,omitempty"`
	// Package is true when the device can serve its installed APK.
	Package bool `json:"package,omitempty"`
}

// LocalSoftware reports the running binary. The Android app passes its
// installed version through DEVICEBRIDGE_APP_VERSION and DEVICEBRIDGE_APP_CODE.
func LocalSoftware() Software {
	s := Software{Core: AppVersion, OS: runtime.GOOS, Arch: runtime.GOARCH}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range info.Settings {
			switch setting.Key {
			case "vcs.revision":
				s.Revision = setting.Value[:min(12, len(setting.Value))]
			case "vcs.time":
				if t, err := time.Parse(time.RFC3339, setting.Value); err == nil {
					s.BuiltAt = t.UnixMilli()
				}
			case "vcs.modified":
				s.Modified = setting.Value == "true"
			}
		}
	}
	s.App = strings.TrimSpace(os.Getenv("DEVICEBRIDGE_APP_VERSION"))
	s.AppCode, _ = strconv.ParseInt(os.Getenv("DEVICEBRIDGE_APP_CODE"), 10, 64)
	if abis := os.Getenv("DEVICEBRIDGE_ABIS"); abis != "" {
		s.ABIs = strings.Split(abis, ",")
	}
	return s
}
