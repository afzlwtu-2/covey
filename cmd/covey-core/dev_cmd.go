//go:build !slim || developer || agents || mcp

// `covey dev`: Developer Mode from the command line — switch it, read the app's logs and errors, inspect and drive its screens and take screenshots, on this device or on a paired one (--peer).
package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"covey/internal/devmode"
	"covey/internal/netgw"
	"covey/internal/opgrant"
	"covey/internal/storage"
	"covey/protocol"
)

const devUsage = `dev mode [on|off]                 show or switch Developer Mode on this device
dev [--peer PEER] status          switch state and whether the app is running
dev [--peer PEER] logs [-n N] [--grep RE]   system log lines of the app, its agent and Termux
dev [--peer PEER] errors          errors the app caught (Flutter, Dart, core calls)
dev [--peer PEER] console [-n N]  the app's debugPrint output
dev [--peer PEER] trace [-n N]    the debug & flow trace (screens, flows, errors)
dev [--peer PEER] tree [--all]    what is on screen: id, label, value, actions, rect
dev [--peer PEER] find TEXT       on-screen nodes whose label, value, hint or tooltip contain TEXT
dev [--peer PEER] tap TARGET [--long]   TARGET: visible text, #ID from tree, or X,Y (logical px)
dev [--peer PEER] text TARGET VALUE     replace a text field's value
dev [--peer PEER] submit          the focused field's keyboard action (done, search, send…)
dev [--peer PEER] scroll [TARGET] up|down|left|right   down shows what is further down
dev [--peer PEER] drag X1,Y1 X2,Y2
dev [--peer PEER] back            the system Back action
dev [--peer PEER] screenshot [-o FILE] [--scale S]
dev [--peer PEER] raw -           read a JSON request ({"op":…}) from stdin`

// devTarget turns "#12", "120,340" or text into request fields.
func devTarget(req devmode.Request, target string) {
	if id, ok := strings.CutPrefix(target, "#"); ok {
		if n, err := strconv.Atoi(id); err == nil {
			req["id"] = n
			return
		}
	}
	if x, y, ok := strings.Cut(target, ","); ok {
		fx, errX := strconv.ParseFloat(strings.TrimSpace(x), 64)
		fy, errY := strconv.ParseFloat(strings.TrimSpace(y), 64)
		if errX == nil && errY == nil {
			req["x"], req["y"] = fx, fy
			return
		}
	}
	req["text"] = target
}

func devPoint(s string) ([2]float64, error) {
	x, y, ok := strings.Cut(s, ",")
	fx, errX := strconv.ParseFloat(strings.TrimSpace(x), 64)
	fy, errY := strconv.ParseFloat(strings.TrimSpace(y), 64)
	if !ok || errX != nil || errY != nil {
		return [2]float64{}, fmt.Errorf("want X,Y, got %q", s)
	}
	return [2]float64{fx, fy}, nil
}

// parseDevRequest builds the request for one dev command line (after "dev").
func parseDevRequest(a []string, stdin io.Reader) (devmode.Request, string, error) {
	if len(a) == 0 {
		return nil, "", errors.New(devUsage)
	}
	req := devmode.Request{"op": a[0]}
	out := ""
	rest := a[1:]
	var pos []string
	for i := 0; i < len(rest); i++ {
		switch f := rest[i]; f {
		case "-n", "--lines", "--grep", "-o", "--output", "--scale":
			if i+1 >= len(rest) {
				return nil, "", fmt.Errorf("%s needs a value", f)
			}
			v := rest[i+1]
			i++
			switch f {
			case "-n", "--lines":
				n, err := strconv.Atoi(v)
				if err != nil {
					return nil, "", fmt.Errorf("%s: %w", f, err)
				}
				req["lines"] = n
			case "--grep":
				req["grep"] = v
			case "-o", "--output":
				out = v
			case "--scale":
				s, err := strconv.ParseFloat(v, 64)
				if err != nil || s <= 0 || s > 4 {
					return nil, "", errors.New("--scale wants a number between 0 and 4")
				}
				req["scale"] = s
			}
		case "--all":
			req["all"] = true
		case "--long":
			req["long"] = true
		default:
			pos = append(pos, f)
		}
	}
	switch a[0] {
	case "status", "errors", "console", "trace", "logs", "back", "submit", "screenshot":
		if len(pos) != 0 {
			return nil, "", errors.New(devUsage)
		}
	case "tree":
		if len(pos) != 0 {
			return nil, "", errors.New(devUsage)
		}
	case "find":
		if len(pos) != 1 {
			return nil, "", errors.New(devUsage)
		}
		req["text"] = pos[0]
	case "tap":
		if len(pos) != 1 {
			return nil, "", errors.New(devUsage)
		}
		devTarget(req, pos[0])
	case "text":
		if len(pos) != 2 {
			return nil, "", errors.New(devUsage)
		}
		devTarget(req, pos[0])
		req["value"] = pos[1]
	case "scroll":
		if len(pos) < 1 || len(pos) > 2 {
			return nil, "", errors.New(devUsage)
		}
		req["direction"] = pos[len(pos)-1]
		if len(pos) == 2 {
			devTarget(req, pos[0])
		}
	case "drag":
		if len(pos) != 2 {
			return nil, "", errors.New(devUsage)
		}
		from, err := devPoint(pos[0])
		if err != nil {
			return nil, "", err
		}
		to, err := devPoint(pos[1])
		if err != nil {
			return nil, "", err
		}
		req["from"], req["to"] = from[:], to[:]
	case "raw":
		if len(pos) != 1 || pos[0] != "-" {
			return nil, "", errors.New(devUsage)
		}
		raw := devmode.Request{}
		if err := json.NewDecoder(io.LimitReader(stdin, 1<<20)).Decode(&raw); err != nil {
			return nil, "", fmt.Errorf("raw: %w", err)
		}
		return raw, out, nil
	default:
		return nil, "", errors.New(devUsage)
	}
	return req, out, nil
}

func devCommand(s *storage.Store, state string, a []string, stdin io.Reader, dial func() alertPeerDialer) error {
	a = a[1:]
	if len(a) >= 1 && a[0] == "mode" {
		switch {
		case len(a) == 1:
			return output(devmode.Read(state))
		case len(a) == 2 && (a[1] == "on" || a[1] == "off"):
			f, err := devmode.Set(state, a[1] == "on")
			if err != nil {
				return err
			}
			return output(f)
		}
		return errors.New(devUsage)
	}
	peerName := ""
	if len(a) >= 2 && a[0] == "--peer" {
		peerName, a = a[1], a[2:]
	}
	req, outFile, err := parseDevRequest(a, stdin)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	var raw json.RawMessage
	if peerName == "" {
		raw, err = devmode.Handle(ctx, state, req)
	} else {
		peer, perr := s.Peer(peerName)
		if perr != nil || peer.Status != "paired" {
			return errors.New("paired device not found")
		}
		peerEndpoint = agentEndpoint(state)
		raw, err = peerDeveloper(ctx, dial(), peer.ID, req)
	}
	if err != nil {
		return err
	}
	if req.Op() == "screenshot" {
		return saveDevScreenshot(raw, outFile)
	}
	_, err = os.Stdout.Write(append(bytes.TrimSpace(raw), '\n'))
	return err
}

// peerDeveloper sends one request to a paired device's agent. It reads larger replies
// than peerJSON, for screenshots.
func peerDeveloper(ctx context.Context, dial alertPeerDialer, peerID string, req devmode.Request) (json.RawMessage, error) {
	return peerDeveloperWith(ctx, dial, peerID, req, os.Getenv("COVEY_OPERATOR_GRANT"))
}

// peerDeveloperWith also presents an operator grant (opgrant.ScopeDev), which reaches the
// operating device's Developer Mode without its "Terminal and commands" permission.
func peerDeveloperWith(ctx context.Context, dial alertPeerDialer, peerID string, req devmode.Request, grant string) (json.RawMessage, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	hc := &http.Client{Transport: &http.Transport{
		DisableKeepAlives: true,
		DialTLSContext:    func(ctx context.Context, _, _ string) (net.Conn, error) { return dial(ctx, peerID) },
	}}
	hreq, err := http.NewRequestWithContext(netgw.WithFeature(ctx, "operator"), http.MethodPost, "https://covey.peer"+devmode.Path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	hreq.Header.Set("X-Covey-Version", "1")
	hreq.Header.Set("Content-Type", "application/json")
	if grant != "" {
		hreq.Header.Set(opgrant.Header, grant)
	}
	res, err := hc.Do(hreq)
	if err != nil {
		return nil, fmt.Errorf("cannot reach the device: %w", err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, devmode.MaxResponse))
	if err != nil {
		return nil, err
	}
	if res.StatusCode >= 300 {
		var pe protocol.Error
		_ = json.Unmarshal(raw, &pe)
		if res.StatusCode == http.StatusNotFound && pe.Code == "" {
			return nil, errors.New("Covey on that device is too old for Developer Mode; upgrade it first")
		}
		return nil, &peerAPIError{Status: res.StatusCode, Code: pe.Code, Message: pe.Message}
	}
	return raw, nil
}

func saveDevScreenshot(raw json.RawMessage, path string) error {
	var shot struct {
		PNG    string  `json:"png"`
		Width  int     `json:"width"`
		Height int     `json:"height"`
		Scale  float64 `json:"scale"`
		State  string  `json:"app_state"`
		Source string  `json:"source"`
	}
	if err := json.Unmarshal(raw, &shot); err != nil || shot.PNG == "" {
		return errors.New("the app sent no screenshot")
	}
	png, err := base64.StdEncoding.DecodeString(shot.PNG)
	if err != nil {
		return err
	}
	if path == "" {
		path = fmt.Sprintf("covey-screen-%s.png", time.Now().UTC().Format("20060102T150405Z"))
	}
	if err := os.WriteFile(path, png, 0o600); err != nil {
		return err
	}
	res := map[string]any{"path": path, "width": shot.Width, "height": shot.Height, "scale": shot.Scale, "bytes": len(png)}
	if shot.Source != "" {
		res["source"] = shot.Source
	}
	if shot.State != "" {
		res["app_state"] = shot.State
		if shot.State != "resumed" {
			res["note"] = "the app was not in the foreground; the image may be stale"
		}
	}
	return output(res)
}
