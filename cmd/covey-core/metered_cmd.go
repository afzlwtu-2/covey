// `covey-core metered`: reads this device's metered/unmetered network state from Covey's own policy (free Wi-Fi list + system metered flag) and adds, removes or replaces unmetered Wi-Fi names (pushing through the running agent so Hub sync runs).
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	gwsocket "covey/internal/netgw/socket"
	"covey/internal/toolupdate"
)

// meteredReport is the JSON output of `covey-core metered --json` and `add|remove|set`.
type meteredReport struct {
	Metered         bool     `json:"metered"`
	Free            bool     `json:"free"`
	Online          bool     `json:"online"`
	WiFi            bool     `json:"wifi,omitempty"`
	SSID            string   `json:"ssid,omitempty"`
	Device          string   `json:"device,omitempty"`
	Source          string   `json:"source"`
	Detail          string   `json:"detail"`
	FreeWiFi        []string `json:"free_wifi"`
	FreeWiFiUpdated int64    `json:"free_wifi_updated,omitempty"`
}

func buildMeteredReport(state string, probe func(string) toolupdate.Network) meteredReport {
	if probe == nil {
		probe = toolupdate.CurrentNetwork
	}
	n := probe(state)
	s := (&toolupdate.Manager{State: state}).Settings()
	free := n.Free(s)
	list := slices.Clone(s.FreeWiFi)
	if list == nil {
		list = []string{}
	}
	return meteredReport{
		Metered:         !free,
		Free:            free,
		Online:          n.Online,
		WiFi:            n.WiFi,
		SSID:            n.SSID,
		Device:          n.Device,
		Source:          n.Source,
		Detail:          n.Why(s),
		FreeWiFi:        list,
		FreeWiFiUpdated: s.FreeWiFiUpdated,
	}
}

func meteredCommand(state string, args []string) error {
	asJSON := false
	var rest []string
	for _, a := range args {
		if a == "--json" {
			asJSON = true
			continue
		}
		rest = append(rest, a)
	}
	if len(rest) == 0 || rest[0] == "status" {
		rep := buildMeteredReport(state, nil)
		if asJSON {
			return output(rep)
		}
		prefix := "metered"
		if rep.Free {
			prefix = "unmetered"
		}
		fmt.Printf("%s: %s\n", prefix, rep.Detail)
		if !rep.Free {
			os.Exit(1)
		}
		return nil
	}

	m := &toolupdate.Manager{State: state}
	s := m.Settings()
	switch rest[0] {
	case "add":
		if len(rest) < 2 {
			return errors.New("usage: metered add SSID")
		}
		name := strings.TrimSpace(strings.Join(rest[1:], " "))
		if name == "" {
			return errors.New("SSID is required")
		}
		if !slices.Contains(s.FreeWiFi, name) {
			s.FreeWiFi = append(s.FreeWiFi, name)
		}
	case "remove", "rm", "del":
		if len(rest) < 2 {
			return errors.New("usage: metered remove SSID")
		}
		name := strings.TrimSpace(strings.Join(rest[1:], " "))
		s.FreeWiFi = slices.DeleteFunc(slices.Clone(s.FreeWiFi), func(w string) bool { return w == name })
	case "set":
		s.FreeWiFi = rest[1:]
	default:
		return fmt.Errorf("usage: metered [--json] | metered add SSID | metered remove SSID | metered set [SSID...]")
	}
	clean, err := toolupdate.CleanFreeWiFi(s.FreeWiFi)
	if err != nil {
		return err
	}
	s.FreeWiFi = clean
	s.FreeWiFiUpdated = time.Now().UnixMilli()

	// Prefer updating via the running agent so Hub sync and live status update immediately.
	if err := putToolUpdateSettings(state, s); err != nil {
		if serr := m.SaveSettings(s); serr != nil {
			return serr
		}
	}
	return output(buildMeteredReport(state, nil))
}

func putToolUpdateSettings(state string, s toolupdate.Settings) error {
	sock := chatSocket(state)
	if _, err := os.Stat(sock); err != nil {
		return err
	}
	body, err := json.Marshal(s)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, "http://unix"+toolupdate.Prefix+"/settings", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	cl := &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d gwsocket.Dialer
				return d.DialContext(ctx, "unix", sock)
			},
		},
	}
	resp, err := cl.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("agent rejected settings (%d): %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return nil
}
