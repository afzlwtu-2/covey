// Covey's GPU helper: prints the Intel GPU's busiest engine as "PERCENT ENGINE" from the i915 perf counters; it is the only Covey program given CAP_PERFMON (covey-core gpu-access on).
package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"covey/internal/sysstats"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 900*time.Millisecond)
	defer cancel()
	pct, engine, err := sysstats.I915Busy(ctx, sysstats.I915PMU, 200*time.Millisecond)
	if err != nil {
		fmt.Fprintln(os.Stderr, "covey-gpu-pmu:", err)
		os.Exit(1)
	}
	fmt.Printf("%d %s\n", pct, engine)
}
