//go:build !slim || relay

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strconv"
	"time"

	"covey/internal/auth"
	"covey/internal/storage"
	"covey/internal/transport/relay"
)

type latencyStats struct {
	N   int     `json:"n"`
	P50 float64 `json:"p50_ms"`
	P95 float64 `json:"p95_ms"`
	P99 float64 `json:"p99_ms"`
	Max float64 `json:"max_ms"`
}

func summarize(samples []time.Duration) latencyStats {
	if len(samples) == 0 {
		return latencyStats{}
	}
	s := slices.Clone(samples)
	slices.Sort(s)
	at := func(q float64) float64 {
		i := min(len(s)-1, int(q*float64(len(s)-1)+0.5))
		return float64(s[i].Microseconds()) / 1000
	}
	return latencyStats{N: len(s), P50: at(0.5), P95: at(0.95), P99: at(0.99), Max: at(1)}
}

// relayBench measures each relay from the owner: ping round trips to the relay and echo
// round trips through it (owner → relay → throwaway echo identity on this machine →
// relay → owner), interleaved so both see the same network. The echo identity is added
// to the signed policy only for the run.
func relayBench(s *storage.Store, id *auth.Identity, args []string) error {
	samples := 100
	if len(args) == 2 && args[0] == "--samples" {
		n, err := strconv.Atoi(args[1])
		if err != nil || n < 5 || n > 5000 {
			return errors.New("--samples must be 5..5000")
		}
		samples = n
	} else if len(args) != 0 {
		return errors.New("relay bench [--samples N]")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	owner, cfg, err := relayClient(s, id)
	if err != nil {
		return err
	}
	if !cfg.IsOwner(id.ID) {
		return errors.New("run relay bench on a relay owner device")
	}
	echoID, err := relay.NewEphemeralSigner()
	if err != nil {
		return err
	}
	plan, err := planRelayPolicy(ctx, s, owner, cfg, func(_ *[]string, peers map[string]string) error {
		peers[echoID.ID] = relay.ClassLimited
		return nil
	})
	if err != nil {
		return err
	}
	doc, err := relay.BuildPolicyFor(cfg.Fleet, plan.owners, plan.peers, plan.epoch)
	if err != nil {
		return err
	}
	for name, e := range owner.PushPolicy(ctx, doc) {
		if e != nil {
			return fmt.Errorf("add bench identity on %s: %w", name, e)
		}
	}
	defer func() {
		// Remove the bench identity again, whatever happened.
		cctx, ccancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer ccancel()
		_, _ = pushRelayPolicy(cctx, s, id)
	}()
	// The temporary epoch is not saved, so the owner agent's policy sync does not treat
	// the relays as stale and remove the bench identity mid-run; the cleanup push below
	// uses a newer epoch anyway.

	echo := &relay.Client{Signer: echoID, Fleet: cfg.Fleet, Relays: owner.Relays, Parked: 2}
	l := echo.Listen(ctx)
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); _, _ = io.Copy(c, c) }()
		}
	}()

	report := map[string]any{"samples": samples, "started_utc": time.Now().UTC().Format(time.RFC3339)}
	for _, ep := range owner.Relays {
		one := &relay.Client{Signer: owner.Signer, Fleet: cfg.Fleet, Relays: []relay.Endpoint{ep}}
		r := map[string]any{}
		report[ep.Name] = r
		var conn net.Conn
		setup := time.Now()
		for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
			if conn, err = one.Dial(ctx, echoID.ID); err == nil {
				break
			}
		}
		if err != nil {
			r["error"] = err.Error()
			continue
		}
		r["first_stream_ms"] = time.Since(setup).Milliseconds()
		probe, err := one.Probe(ctx, ep)
		if err != nil {
			conn.Close()
			r["error"] = err.Error()
			continue
		}
		var pings, echoes []time.Duration
		msg, got := make([]byte, 32), make([]byte, 32)
		failures := 0
		for i := 0; i < samples; i++ {
			pctx, pcancel := context.WithTimeout(ctx, 5*time.Second)
			if d, e := probe.RTT(pctx); e == nil {
				pings = append(pings, d)
			} else {
				failures++
			}
			pcancel()
			start := time.Now()
			_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
			if _, e := conn.Write(msg); e != nil {
				failures++
				break
			}
			if _, e := io.ReadFull(conn, got); e != nil {
				failures++
				break
			}
			echoes = append(echoes, time.Since(start))
			time.Sleep(20 * time.Millisecond) // typing pace, not a flood
		}
		probe.Close()
		ping, through := summarize(pings), summarize(echoes)
		r["ping_to_relay"] = ping
		r["echo_through_relay"] = through
		r["overhead_p50_ms"] = through.P50 - 2*ping.P50
		r["failures"] = failures

		// Throughput: 4 MiB echoed back.
		_ = conn.SetDeadline(time.Now().Add(120 * time.Second))
		payload := make([]byte, 4<<20)
		start := time.Now()
		go func() { _, _ = conn.Write(payload) }()
		if _, e := io.ReadFull(conn, make([]byte, len(payload))); e == nil {
			r["echo_mib_per_s"] = float64(len(payload)) / (1 << 20) / time.Since(start).Seconds()
		} else {
			r["throughput_error"] = e.Error()
		}
		conn.Close()
		// Fresh stream setup through a parked connection, a few times.
		var setups []time.Duration
		for i := 0; i < 5; i++ {
			t0 := time.Now()
			c, e := one.Dial(ctx, echoID.ID)
			if e != nil {
				continue
			}
			setups = append(setups, time.Since(t0))
			c.Close()
			time.Sleep(300 * time.Millisecond) // let a parked connection refill
		}
		r["stream_setup"] = summarize(setups)
	}
	report["finished_utc"] = time.Now().UTC().Format(time.RFC3339)
	return output(report)
}
