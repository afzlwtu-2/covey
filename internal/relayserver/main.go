// Command-line entry for a relay (`covey-core relay-serve`), shared with tests: the Rust covey-relay's flags and its COVEY_RELAY_PING_MS setting.
package relayserver

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"strconv"
	"time"
)

type stringList []string

func (l *stringList) String() string     { return fmt.Sprint(*l) }
func (l *stringList) Set(v string) error { *l = append(*l, v); return nil }

// Usage is the relay's command line.
const Usage = "usage: covey-core relay-serve --name NAME --fleet OWNER_DEVICE_ID [--fleet ...] [--listen 127.0.0.1:4317] [--state DIR] [--push-gateway 127.0.0.1:4318 --push-client FIREBASE_CLIENT.json]"

// Main runs a relay from command-line arguments until ctx ends. pingMS is the value of
// COVEY_RELAY_PING_MS (empty for the 15 s default); ready, when set, gets the listen address.
func Main(ctx context.Context, args []string, pingMS, version string, logf func(string, ...any), ready func(net.Addr)) error {
	fs := flag.NewFlagSet("relay-serve", flag.ContinueOnError)
	listen := fs.String("listen", "127.0.0.1:4317", "address to listen on (loopback behind a reverse proxy, or a public port)")
	name := fs.String("name", "", "this relay's name, at most 32 characters (required)")
	var fleets stringList
	fs.Var(&fleets, "fleet", "owner device ID whose devices may use this relay (repeatable, required)")
	state := fs.String("state", "", "directory for the signed policies and push tokens")
	pushGateway := fs.String("push-gateway", "", "covey-core push-gateway address, for example 127.0.0.1:4318")
	pushClient := fs.String("push-client", "", "Firebase client options handed to devices (with --push-gateway)")
	showVersion := fs.Bool("version", false, "print the version")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *showVersion {
		fmt.Println("covey-relay (covey-core)", version)
		return nil
	}
	if *name == "" || len(fleets) == 0 || (*pushGateway == "") != (*pushClient == "") {
		return errors.New(Usage)
	}
	cfg := Config{Name: *name, Fleets: fleets, StateDir: *state, PushGateway: *pushGateway, Version: version, Logf: logf}
	if ms, err := strconv.Atoi(pingMS); err == nil && ms >= 100 && ms <= 60_000 {
		cfg.PingEvery = time.Duration(ms) * time.Millisecond
	}
	if *pushClient != "" {
		client, err := LoadPushClient(*pushClient)
		if err != nil {
			return fmt.Errorf("--push-client %s: %w", *pushClient, err)
		}
		cfg.PushClient = client
	}
	srv, err := New(cfg)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	if logf != nil {
		logf("covey-relay started name=%s listen=%s version=%s", *name, ln.Addr(), version)
	}
	if ready != nil {
		ready(ln.Addr())
	}
	err = srv.Serve(ctx, ln)
	if logf != nil {
		logf("covey-relay stopping")
	}
	return err
}
