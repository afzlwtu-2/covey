//go:build !slim || agents || mcp

// The Android main agent's credential-store device key: the app unwraps it from the Android Keystore and writes it on the agent's stdin ({"hub_device_key":"<base64>"}), answering the agent's {"hub_device_key":"want"} on stderr.
package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"runtime"

	"covey/internal/hubstore"
)

// heldDeviceKey is set in the Android main agent only; elsewhere the key file is used.
var heldDeviceKey *hubstore.HeldKey

func init() {
	forwardDeviceKey = func(line []byte) {
		var m struct {
			Key     *string `json:"hub_device_key"`
			KeyFail *string `json:"hub_device_key_error"`
		}
		if json.Unmarshal(line, &m) == nil && (m.Key != nil || m.KeyFail != nil) {
			takeDeviceKey(m.Key, m.KeyFail)
		}
	}
}

// startDeviceKey asks the app for the device key when this is Android's main agent.
func startDeviceKey() *hubstore.HeldKey {
	if runtime.GOOS != "android" || os.Getenv("COVEY_DIRECT_AGENT") == "1" || os.Getenv("COVEY_KEYSTORE_KEY") == "0" {
		return nil
	}
	heldDeviceKey = hubstore.NewHeldKey(func() { fmt.Fprintln(os.Stderr, `{"hub_device_key":"want"}`) })
	heldDeviceKey.Ask()
	return heldDeviceKey
}

// takeDeviceKey handles the app's answer.
func takeDeviceKey(key, fail *string) {
	if heldDeviceKey == nil {
		return
	}
	if fail != nil {
		heldDeviceKey.Fail(*fail)
		fmt.Fprintf(os.Stderr, "{\"hub_device_key_status\":%q}\n", "failed")
		return
	}
	if *key == "want" {
		return
	}
	raw, err := base64.StdEncoding.DecodeString(*key)
	if err == nil {
		err = heldDeviceKey.Set(raw)
	}
	for i := range raw {
		raw[i] = 0
	}
	status := "ok"
	if err != nil {
		status = err.Error()
	}
	fmt.Fprintf(os.Stderr, "{\"hub_device_key_status\":%q}\n", status)
}
