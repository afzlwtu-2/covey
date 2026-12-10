package main

import (
	"fmt"
	"os"
	"strings"

	"covey/internal/tmuxtabs"
)

// `covey tmux-tabs refresh [SESSION]` runs from the Termux ~/.tmux.conf status-right every few
// seconds, so it is dispatched here, before main() and its state setup, to stay cheap. The
// $PREFIX/bin/covey wrapper passes `--state DIR` first.
func init() {
	args := os.Args[1:]
	if len(args) >= 2 && args[0] == "--state" {
		args = args[2:]
	} else if len(args) >= 1 && strings.HasPrefix(args[0], "--state=") {
		args = args[1:]
	}
	if len(args) == 0 || args[0] != "tmux-tabs" {
		return
	}
	fmt.Println(tmuxtabs.Main(args[1:]))
	os.Exit(0)
}
