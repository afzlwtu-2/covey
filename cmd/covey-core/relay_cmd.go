package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"devicebridge/internal/auth"
	"devicebridge/internal/storage"
	"devicebridge/internal/transport"
	"devicebridge/internal/transport/relay"
)

const relayUsage = `relay status
relay setup --relay NAME=ws://HOST/.covey-relay/v1/ws[,wss://HOST/...] [--relay ...]
                                                                      (owner: this device signs the policy;
                                                                       ws:// avoids TLS-in-TLS, wss:// is the fallback)
relay join --fleet OWNER_ID --relay NAME=URL [--relay ...]             (other devices)
relay approve PEER trusted|limited|off                                (owner; pushes policy)
relay push                                                            (owner)
relay enable | relay disable
relay ping PEER                                                       (mTLS handshake over the relay)`

// relayClient builds a relay client from saved settings.
func relayClient(s *storage.Store, id *auth.Identity) (*relay.Client, storage.RelaySettings, error) {
	cfg, err := s.RelaySettings(context.Background())
	if err != nil {
		return nil, cfg, err
	}
	if !cfg.Enabled || cfg.Fleet == "" || len(cfg.Relays) == 0 {
		return nil, cfg, relay.ErrNotEnabled
	}
	signer, err := relay.NewSigner(id.Certificate)
	if err != nil {
		return nil, cfg, err
	}
	eps := make([]relay.Endpoint, 0, len(cfg.Relays))
	for _, r := range cfg.Relays {
		eps = append(eps, relay.Endpoint{Name: r.Name, URL: r.URL, Fallback: r.Fallback})
	}
	return &relay.Client{Signer: signer, Fleet: cfg.Fleet, Relays: eps}, cfg, nil
}

func parseRelayFlags(args []string) (fleet string, relays []storage.RelayEndpoint, err error) {
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--fleet":
			if i+1 >= len(args) {
				return "", nil, errors.New("--fleet needs a device ID")
			}
			fleet = args[i+1]
			i++
		case "--relay":
			if i+1 >= len(args) {
				return "", nil, errors.New("--relay needs NAME=URL")
			}
			name, u, ok := strings.Cut(args[i+1], "=")
			if !ok {
				return "", nil, errors.New("--relay needs NAME=URL[,FALLBACK_URL]")
			}
			primary, fallback, _ := strings.Cut(u, ",")
			relays = append(relays, storage.RelayEndpoint{Name: name, URL: primary, Fallback: fallback})
			i++
		default:
			return "", nil, fmt.Errorf("unknown argument %q", args[i])
		}
	}
	return fleet, relays, nil
}

func pushRelayPolicy(ctx context.Context, s *storage.Store, id *auth.Identity) (map[string]string, error) {
	cfg, err := s.RelaySettings(ctx)
	if err != nil {
		return nil, err
	}
	if cfg.Fleet != id.ID {
		return nil, errors.New("only the relay owner device can push the policy")
	}
	// Only devices that are still paired keep relay access.
	peers := map[string]string{}
	for pid, class := range cfg.Peers {
		if p, e := s.Peer(pid); e == nil && p.Status == "paired" {
			peers[pid] = class
		}
	}
	epoch := max(time.Now().UnixMilli(), cfg.Epoch+1)
	doc, err := relay.BuildPolicy(id.ID, peers, epoch)
	if err != nil {
		return nil, err
	}
	c, _, err := relayClient(s, id)
	if err != nil {
		return nil, err
	}
	results := map[string]string{}
	ok := false
	for name, e := range c.PushPolicy(ctx, doc) {
		if e != nil {
			results[name] = e.Error()
		} else {
			results[name] = "ok"
			ok = true
		}
	}
	if !ok {
		return results, errors.New("no relay accepted the policy")
	}
	cfg.Epoch = epoch
	_, err = s.SaveRelaySettings(ctx, cfg)
	return results, err
}

func relayCommand(s *storage.Store, id *auth.Identity, stateDir string, a []string) error {
	if len(a) < 2 {
		return errors.New(relayUsage)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	switch a[1] {
	case "status":
		cfg, err := s.RelaySettings(ctx)
		if err != nil {
			return err
		}
		status := map[string]any{"device": id.ID, "settings": cfg, "owner": cfg.Fleet != "" && cfg.Fleet == id.ID}
		if raw, e := os.ReadFile(filepath.Join(stateDir, relayStatusFile)); e == nil {
			status["agent"] = json.RawMessage(raw)
		}
		if c, _, err := relayClient(s, id); err == nil {
			lctx, lcancel := context.WithTimeout(ctx, 10*time.Second)
			start := time.Now()
			peers, failures := c.List(lctx)
			lcancel()
			errs := map[string]string{}
			for k, v := range failures {
				errs[k] = v.Error()
			}
			status["visible_online"] = peers
			status["relay_errors"] = errs
			status["check_ms"] = time.Since(start).Milliseconds()
		}
		return output(status)
	case "setup", "join":
		fleet, relays, err := parseRelayFlags(a[2:])
		if err != nil {
			return err
		}
		cfg, err := s.RelaySettings(ctx)
		if err != nil {
			return err
		}
		if a[1] == "setup" {
			if fleet != "" && fleet != id.ID {
				return errors.New("setup makes this device the owner; use join on other devices")
			}
			fleet = id.ID
		} else if fleet == "" || fleet == id.ID {
			return errors.New("join needs the owner's device ID (--fleet)")
		}
		if cfg.Fleet != strings.ToLower(fleet) {
			cfg.Peers, cfg.Epoch = map[string]string{}, 0
		}
		cfg.Fleet, cfg.Enabled = fleet, true
		if len(relays) > 0 {
			cfg.Relays = relays
		}
		if cfg, err = s.SaveRelaySettings(ctx, cfg); err != nil {
			return err
		}
		out := map[string]any{"settings": cfg}
		if a[1] == "setup" {
			res, perr := pushRelayPolicy(ctx, s, id)
			out["policy"] = res
			if perr != nil {
				out["policy_error"] = perr.Error()
			}
			out["join_command"] = joinCommand(cfg)
		}
		return output(out)
	case "approve":
		if len(a) != 4 {
			return errors.New("relay approve PEER trusted|limited|off")
		}
		cfg, err := s.RelaySettings(ctx)
		if err != nil {
			return err
		}
		if cfg.Fleet != id.ID {
			return errors.New("only the relay owner device approves relay access")
		}
		peer, ok := matchAgentSSHPeer(s, a[2])
		if !ok {
			return errors.New("paired peer not found")
		}
		if a[3] == "off" {
			delete(cfg.Peers, peer.ID)
		} else {
			cfg.Peers[peer.ID] = a[3]
		}
		if _, err := s.SaveRelaySettings(ctx, cfg); err != nil {
			return err
		}
		res, err := pushRelayPolicy(ctx, s, id)
		if err != nil {
			return fmt.Errorf("saved, but policy push failed: %w (%v)", err, res)
		}
		return output(map[string]any{"peer": peer.ID, "name": peer.Name, "class": a[3], "policy": res})
	case "push":
		res, err := pushRelayPolicy(ctx, s, id)
		if err != nil {
			return fmt.Errorf("%w (%v)", err, res)
		}
		return output(map[string]any{"policy": res})
	case "enable", "disable":
		cfg, err := s.RelaySettings(ctx)
		if err != nil {
			return err
		}
		cfg.Enabled = a[1] == "enable"
		if cfg, err = s.SaveRelaySettings(ctx, cfg); err != nil {
			return err
		}
		return output(cfg)
	case "ping":
		if len(a) != 3 {
			return errors.New("relay ping PEER")
		}
		peer, ok := matchAgentSSHPeer(s, a[2])
		if !ok {
			return errors.New("paired peer not found")
		}
		c, _, err := relayClient(s, id)
		if err != nil {
			return err
		}
		start := time.Now()
		raw, err := c.Dial(ctx, peer.ID)
		if err != nil {
			return err
		}
		joined := time.Since(start)
		via := ""
		if r, ok := raw.(interface{ RelayName() string }); ok {
			via = r.RelayName()
		}
		conn := tls.Client(raw, id.ClientTLS(peer.ID))
		defer conn.Close()
		if err := conn.HandshakeContext(ctx); err != nil {
			return fmt.Errorf("mTLS over relay: %w", err)
		}
		mtls := time.Since(start)
		// Round trips on the open stream: what interactive traffic such as a terminal feels.
		br := bufio.NewReader(conn)
		var rtts []int64
		for range 5 {
			t0 := time.Now()
			if _, err := io.WriteString(conn, "GET /v1/device HTTP/1.1\r\nHost: "+relay.EndpointHost+"\r\n\r\n"); err != nil {
				return err
			}
			resp, err := http.ReadResponse(br, nil)
			if err != nil {
				return fmt.Errorf("request over relay: %w", err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			rtts = append(rtts, time.Since(t0).Milliseconds())
		}
		return output(map[string]any{"peer": peer.ID, "relay": via,
			"stream_ms": joined.Milliseconds(), "mtls_ms": mtls.Milliseconds(), "request_rtt_ms": rtts})
	default:
		return errors.New(relayUsage)
	}
}

func joinCommand(cfg storage.RelaySettings) string {
	parts := []string{"covey-core", "relay", "join", "--fleet", cfg.Fleet}
	for _, r := range cfg.Relays {
		target := r.URL
		if r.Fallback != "" {
			target += "," + r.Fallback
		}
		parts = append(parts, "--relay", r.Name+"="+target)
	}
	return strings.Join(parts, " ")
}

// relayProvider returns the relay transport when enabled, for agent dials.
func relayProvider(s *storage.Store, id *auth.Identity) (transport.Provider, bool) {
	c, _, err := relayClient(s, id)
	if err != nil {
		return nil, false
	}
	return &relay.Provider{Client: c}, true
}
