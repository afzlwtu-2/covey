// Package sysstats reads this device's CPU, RAM and GPU use for `GET /v1/chat/system`, sharing one bounded sample between every viewer.
package sysstats

import (
	"context"
	"encoding/json"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Stats is the readout, with the keys of the Android app's terminalSystemStats map
// (app/lib/features/system_stats.dart parses both). A part that cannot be read says so
// with its *_available flag and zero figures; nothing is estimated.
type Stats struct {
	CPUAvailable bool    `json:"cpu_available"`
	CPUPercent   int     `json:"cpu_percent"`
	CPUSource    string  `json:"cpu_source"`
	RAMAvailable bool    `json:"ram_available"`
	RAMPercent   int     `json:"ram_percent"`
	RAMUsedGB    float64 `json:"ram_used_gb"`
	RAMTotalGB   float64 `json:"ram_total_gb"`
	GPUAvailable bool    `json:"gpu_available"`
	GPUPercent   int     `json:"gpu_percent"`
	GPUSource    string  `json:"gpu_source"`
	Rooted       bool    `json:"rooted"`
	Shizuku      bool    `json:"shizuku"`
}

// Need names the parts a caller shows, so the others are not read.
type Need struct{ CPU, RAM, GPU bool }

// All is every part.
var All = Need{CPU: true, RAM: true, GPU: true}

// ParseNeed reads `need=cpu,ram,gpu`; an empty or unknown list means every part.
func ParseNeed(s string) Need {
	var n Need
	for _, p := range strings.Split(s, ",") {
		switch strings.ToLower(strings.TrimSpace(p)) {
		case "cpu":
			n.CPU = true
		case "ram", "mem", "memory":
			n.RAM = true
		case "gpu":
			n.GPU = true
		}
	}
	if n == (Need{}) {
		return All
	}
	return n
}

func (n Need) covers(o Need) bool {
	return (n.CPU || !o.CPU) && (n.RAM || !o.RAM) && (n.GPU || !o.GPU)
}

const (
	// Budget bounds one sample, privileged shell start included.
	Budget = 1500 * time.Millisecond
	// cacheFor answers every viewer from one sample taken this recently.
	cacheFor = 500 * time.Millisecond
	// gap separates the two /proc/stat reads when no earlier one is recent enough.
	gap = 250 * time.Millisecond
	// meterMaxAge is how old an earlier counter reading may be to give a percentage.
	meterMaxAge = 30 * time.Second
)

// source reads one sample of the parts in need; it returns within ctx's deadline.
type source interface {
	sample(ctx context.Context, need Need) Stats
}

// Sampler serves the readout. Concurrent callers share one sample in flight, and a
// sample stays the answer for half a second, so several viewers cost one read.
type Sampler struct {
	src    source
	now    func() time.Time
	budget time.Duration

	mu       sync.Mutex
	last     Stats
	lastNeed Need
	lastAt   time.Time
	flight   *flight
}

type flight struct {
	need Need
	done chan struct{}
	out  Stats
}

// New returns the sampler for this platform; state is Covey's state folder (Android
// finds the app's shell-user socket and settings from it).
func New(state string) *Sampler {
	var src source
	switch runtime.GOOS {
	case "android":
		src = newAndroidSource(state)
	case "linux":
		src = newLinuxSource(state)
	default:
		src = noSource{}
	}
	return newSampler(src)
}

func newSampler(src source) *Sampler {
	return &Sampler{src: src, now: time.Now, budget: Budget}
}

type noSource struct{}

func (noSource) sample(context.Context, Need) Stats { return Stats{} }

// Get returns a sample of need, from the shared cache, the sample in flight or a new one.
func (s *Sampler) Get(ctx context.Context, need Need) Stats {
	for {
		s.mu.Lock()
		if !s.lastAt.IsZero() && s.now().Sub(s.lastAt) < cacheFor && s.lastNeed.covers(need) {
			out := s.last
			s.mu.Unlock()
			return out
		}
		f := s.flight
		if f == nil {
			f = &flight{need: need, done: make(chan struct{})}
			s.flight = f
			s.mu.Unlock()
			go s.run(f)
		} else {
			s.mu.Unlock()
		}
		select {
		case <-f.done:
		case <-ctx.Done():
			return Stats{}
		}
		if f.need.covers(need) {
			return f.out
		}
		// That sample skipped a part this caller shows: take the next one.
	}
}

func (s *Sampler) run(f *flight) {
	// The sample runs on its own deadline, so a caller that gives up early does not
	// cut it short for the others waiting on it.
	ctx, cancel := context.WithTimeout(context.Background(), s.budget)
	defer cancel()
	need := f.need
	out := s.src.sample(ctx, need)
	s.mu.Lock()
	f.out = out
	s.last, s.lastNeed, s.lastAt = out, need, s.now()
	s.flight = nil
	s.mu.Unlock()
	close(f.done)
}

// ServeHTTP answers `GET /v1/chat/system[?need=cpu,ram,gpu]`.
func (s *Sampler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), s.budget+250*time.Millisecond)
	defer cancel()
	out := s.Get(ctx, ParseNeed(r.URL.Query().Get("need")))
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(out)
}
