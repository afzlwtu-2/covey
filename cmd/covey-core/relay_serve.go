//go:build !slim || relay

// `covey-core relay-serve`: runs a Covey relay inside covey-core with the Rust covey-relay's flags, state files and wire protocol, so a Server Agent can relay without a second program.
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"covey/internal/relayserver"
	"covey/protocol"
)

func relayServeMain(args []string) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	logf := log.New(os.Stderr, "", log.LstdFlags|log.LUTC).Printf
	if err := relayserver.Main(ctx, args, os.Getenv("COVEY_RELAY_PING_MS"), protocol.GoCoreVersion, logf, nil); err != nil {
		fmt.Fprintln(os.Stderr, "relay-serve:", err)
		os.Exit(2)
	}
}
