// The relay inside the agent: `covey-core agent --relay-name NAME --relay-fleet OWNER …` serves a Covey relay from the same process and service as the Server Agent, restarting it when it stops, so a server needs no separate relay service.
package main

import (
	"context"
	"log"
	"os"
	"time"

	"covey/internal/relayserver"
	"covey/protocol"
)

type embeddedRelay struct {
	name        string
	fleets      []string
	listen      string
	state       string
	pushGateway string
	pushClient  string
}

// relayArgs are the relay-serve flags for these settings.
func (r embeddedRelay) relayArgs() []string {
	args := []string{"--name", r.name, "--listen", r.listen}
	for _, f := range r.fleets {
		args = append(args, "--fleet", f)
	}
	if r.state != "" {
		args = append(args, "--state", r.state)
	}
	if r.pushGateway != "" && r.pushClient != "" {
		args = append(args, "--push-gateway", r.pushGateway, "--push-client", r.pushClient)
	}
	return args
}

// runEmbeddedRelay serves the relay until ctx ends. A failure (a taken port, a bad file) is
// logged and retried every 10 seconds, so the agent itself keeps running.
func runEmbeddedRelay(ctx context.Context, r embeddedRelay) {
	logf := log.New(os.Stderr, "relay: ", log.LstdFlags|log.LUTC).Printf
	for ctx.Err() == nil {
		if err := relayserver.Main(ctx, r.relayArgs(), os.Getenv("COVEY_RELAY_PING_MS"), protocol.GoCoreVersion, logf, nil); err != nil && ctx.Err() == nil {
			logf("stopped: %v; retrying in 10 s", err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(10 * time.Second):
		}
	}
}
