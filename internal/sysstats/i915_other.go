//go:build !linux

// Platforms without Linux perf: no Intel GPU counters.
package sysstats

import (
	"context"
	"errors"
	"time"
)

const I915PMU = ""
const I915Helper = "covey-gpu-pmu"

var ErrPMUDenied = errors.New("no GPU counters on this platform")

func I915Busy(context.Context, string, time.Duration) (int, string, error) {
	return 0, "", errors.New("no GPU counters on this platform")
}

func I915ViaHelper(context.Context, string) (int, string, error) {
	return 0, "", errors.New("no GPU counters on this platform")
}
