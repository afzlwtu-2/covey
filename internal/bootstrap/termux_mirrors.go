// Picks the two or three fastest up-to-date Termux package mirrors for this network, points
// APT and pkg at them and removes the other mirror definitions, so updates never wander
// across Termux's long list of mirrors.
package bootstrap

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	termuxMirrorsKept      = 3
	termuxMirrorsProbed    = 5 // the fastest by latency get a throughput probe
	termuxMirrorSampleSize = 192 << 10
	termuxMirrorStale      = 36 * time.Hour
)

// termuxMirror is one file under $PREFIX/etc/termux/mirrors, which pkg sources as shell.
type termuxMirror struct {
	Path   string `json:"-"`
	Group  string `json:"group"`
	Name   string `json:"name"`
	Main   string `json:"main"`
	Root   string `json:"root,omitempty"`
	X11    string `json:"x11,omitempty"`
	Weight int    `json:"weight"`
	raw    []byte
}

// termuxMirrorChoice is what Covey picked; it lives outside the mirrors tree (pkg reads every
// file under chosen_mirrors as a mirror).
type termuxMirrorChoice struct {
	Chosen    []termuxMirror `json:"chosen"`
	CheckedAt time.Time      `json:"checked_at"`
}

type termuxMirrorScore struct {
	mirror   termuxMirror
	latency  time.Duration
	sample   time.Duration
	released time.Time
}

func termuxMirrorsDir(prefix string) string { return filepath.Join(prefix, "etc", "termux", "mirrors") }
func termuxChosenMirrors(prefix string) string {
	return filepath.Join(prefix, "etc", "termux", "chosen_mirrors")
}
func termuxMirrorChoicePath(prefix string) string {
	return filepath.Join(prefix, "etc", "covey", "mirrors.json")
}

func parseTermuxMirror(path string, raw []byte) (termuxMirror, bool) {
	m := termuxMirror{Path: path, Name: filepath.Base(path), Group: filepath.Base(filepath.Dir(path)), Weight: 1, raw: raw}
	sc := bufio.NewScanner(strings.NewReader(string(raw)))
	for sc.Scan() {
		key, value, ok := strings.Cut(strings.TrimSpace(sc.Text()), "=")
		if !ok || strings.HasPrefix(key, "#") {
			continue
		}
		value = strings.Trim(strings.TrimSpace(value), `"'`)
		switch key {
		case "MAIN":
			m.Main = strings.TrimRight(value, "/")
		case "ROOT":
			m.Root = strings.TrimRight(value, "/")
		case "X11":
			m.X11 = strings.TrimRight(value, "/")
		case "WEIGHT":
			if w, err := strconv.Atoi(value); err == nil {
				m.Weight = w
			}
		}
	}
	return m, strings.HasPrefix(m.Main, "https://")
}

// termuxMirrorFiles lists every mirror definition file: one per mirror in the region
// directories, plus mirrors/default (packages-cf.termux.dev) at the top level.
func termuxMirrorFiles(prefix string) []string {
	var out []string
	base := termuxMirrorsDir(prefix)
	skip := func(name string) bool {
		return strings.HasSuffix(name, ".dpkg-old") || strings.HasSuffix(name, ".dpkg-new") || strings.HasSuffix(name, "~")
	}
	entries, _ := os.ReadDir(base)
	for _, e := range entries {
		if e.Type().IsRegular() && !skip(e.Name()) {
			out = append(out, filepath.Join(base, e.Name()))
			continue
		}
		if !e.IsDir() {
			continue
		}
		files, _ := os.ReadDir(filepath.Join(base, e.Name()))
		for _, f := range files {
			if f.Type().IsRegular() && !skip(f.Name()) {
				out = append(out, filepath.Join(base, e.Name(), f.Name()))
			}
		}
	}
	return out
}

// listTermuxMirrors reads every HTTPS mirror definition, once per URL (some mirrors are
// listed under two regions).
func listTermuxMirrors(prefix string) []termuxMirror {
	var out []termuxMirror
	seen := map[string]bool{}
	base := termuxMirrorsDir(prefix)
	for _, path := range termuxMirrorFiles(prefix) {
		raw, err := os.ReadFile(path)
		if err != nil || len(raw) > 4096 {
			continue
		}
		m, ok := parseTermuxMirror(path, raw)
		if filepath.Dir(path) == base {
			m.Group = "default"
		}
		if ok && !seen[m.Main] {
			seen[m.Main] = true
			out = append(out, m)
		}
	}
	return out
}

func termuxPackageArch() string {
	switch runtime.GOARCH {
	case "amd64":
		return "x86_64"
	case "386":
		return "i686"
	case "arm":
		return "arm"
	default:
		return "aarch64"
	}
}

// releaseDate reads the Date field of an APT Release file.
func releaseDate(body []byte) (time.Time, bool) {
	for _, line := range strings.Split(string(body), "\n") {
		if v, ok := strings.CutPrefix(line, "Date:"); ok {
			// Termux writes "Tue, 8 Dec 2026 14:11:47 UTC": the day is not zero-padded.
			for _, layout := range []string{"Mon, _2 Jan 2006 15:04:05 MST", "Mon, _2 Jan 2006 15:04:05 -0700", time.RFC1123, time.RFC1123Z} {
				if t, err := time.Parse(layout, strings.TrimSpace(v)); err == nil {
					return t, true
				}
			}
			return time.Time{}, false
		}
	}
	return time.Time{}, false
}

func probeGet(ctx context.Context, client *http.Client, url string, limit int64, ranged bool) ([]byte, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", "Covey mirror check")
	if ranged {
		req.Header.Set("Range", fmt.Sprintf("bytes=0-%d", limit-1))
	}
	start := time.Now()
	res, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusPartialContent {
		return nil, 0, fmt.Errorf("HTTP %d", res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, limit))
	if err != nil {
		return nil, 0, err
	}
	return body, time.Since(start), nil
}

// rankTermuxMirrors measures every mirror's Release file (latency and freshness), then the
// fastest few download a sample of the package index, and returns them fastest first.
func rankTermuxMirrors(ctx context.Context, client *http.Client, mirrors []termuxMirror, arch string) []termuxMirrorScore {
	scores := make([]termuxMirrorScore, 0, len(mirrors))
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 24)
	for _, m := range mirrors {
		wg.Add(1)
		go func(m termuxMirror) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()
			pctx, cancel := context.WithTimeout(ctx, 6*time.Second)
			defer cancel()
			// Only the head is needed for Date; a ranged read keeps the check small.
			body, took, err := probeGet(pctx, client, m.Main+"/dists/stable/Release", 4<<10, true)
			if err != nil {
				return
			}
			date, ok := releaseDate(body)
			if !ok {
				return
			}
			mu.Lock()
			scores = append(scores, termuxMirrorScore{mirror: m, latency: took, released: date})
			mu.Unlock()
		}(m)
	}
	wg.Wait()
	if len(scores) == 0 {
		return nil
	}
	// A mirror that has not synced recently serves old or missing packages.
	newest := time.Time{}
	for _, s := range scores {
		if s.released.After(newest) {
			newest = s.released
		}
	}
	scores = slices.DeleteFunc(scores, func(s termuxMirrorScore) bool { return newest.Sub(s.released) > termuxMirrorStale })
	sort.Slice(scores, func(i, j int) bool { return scores[i].latency < scores[j].latency })
	if len(scores) > termuxMirrorsProbed {
		scores = scores[:termuxMirrorsProbed]
	}
	// Throughput decides among the closest mirrors: a small ranged read of the package index.
	for i := range scores {
		pctx, cancel := context.WithTimeout(ctx, 8*time.Second)
		url := scores[i].mirror.Main + "/dists/stable/main/binary-" + arch + "/Packages"
		_, took, err := probeGet(pctx, client, url, termuxMirrorSampleSize, true)
		cancel()
		if err != nil {
			scores[i].sample = time.Hour
			continue
		}
		scores[i].sample = took
	}
	sort.SliceStable(scores, func(i, j int) bool { return scores[i].sample < scores[j].sample })
	return slices.DeleteFunc(scores, func(s termuxMirrorScore) bool { return s.sample == time.Hour })
}

// applyTermuxMirrorChoice writes chosen_mirrors (a directory, which pkg rotates through),
// points APT's lists at the fastest mirror and records the choice.
func applyTermuxMirrorChoice(prefix string, chosen []termuxMirror) error {
	if len(chosen) == 0 {
		return errors.New("no mirror to apply")
	}
	dir := termuxChosenMirrors(prefix)
	for _, d := range []string{filepath.Dir(dir), filepath.Join(prefix, "etc", "apt", "sources.list.d")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	stage, err := os.MkdirTemp(filepath.Dir(dir), ".chosen_mirrors-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	for _, m := range chosen {
		if err := os.WriteFile(filepath.Join(stage, m.Group+"-"+m.Name), m.raw, 0o644); err != nil {
			return err
		}
	}
	if err := os.Chmod(stage, 0o755); err != nil {
		return err
	}
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if err := os.Rename(stage, dir); err != nil {
		return err
	}
	best := chosen[0]
	apt := filepath.Join(prefix, "etc", "apt")
	if err := writeTermuxConfig(filepath.Join(apt, "sources.list"),
		[]byte("# Chosen by Covey: the fastest Termux mirror here (see $PREFIX/etc/covey/mirrors.json)\ndeb "+best.Main+" stable main\n"), 0o644); err != nil {
		return err
	}
	for _, extra := range []struct{ file, line string }{
		{"root.list", "root stable"}, {"x11.list", "x11 main"},
	} {
		path := filepath.Join(apt, "sources.list.d", extra.file)
		if _, err := os.Stat(path); err != nil {
			continue
		}
		for _, m := range chosen {
			url := m.Root
			if extra.file == "x11.list" {
				url = m.X11
			}
			if url != "" {
				if err := writeTermuxConfig(path, []byte("deb "+url+" "+extra.line+"\n"), 0o644); err != nil {
					return err
				}
				break
			}
		}
	}
	raw, _ := json.MarshalIndent(termuxMirrorChoice{Chosen: chosen, CheckedAt: time.Now().UTC()}, "", "  ")
	if err := os.MkdirAll(filepath.Dir(termuxMirrorChoicePath(prefix)), 0o755); err != nil {
		return err
	}
	return writeTermuxConfig(termuxMirrorChoicePath(prefix), append(raw, '\n'), 0o644)
}

func readTermuxMirrorChoice(prefix string) (termuxMirrorChoice, bool) {
	var c termuxMirrorChoice
	raw, err := os.ReadFile(termuxMirrorChoicePath(prefix))
	if err != nil || json.Unmarshal(raw, &c) != nil || len(c.Chosen) == 0 {
		return c, false
	}
	return c, true
}

// pruneTermuxMirrors removes every mirror definition Covey did not choose, plain-HTTP ones
// included. A termux-tools upgrade can bring them back; chosen_mirrors still limits pkg, and
// the next setup prunes again.
func pruneTermuxMirrors(prefix string, chosen []termuxMirror) int {
	keep := map[string]bool{}
	for _, m := range chosen {
		// The recorded choice may come from an older layout; match the file by region and name.
		keep[filepath.Join(m.Group, m.Name)] = true
	}
	base := termuxMirrorsDir(prefix)
	removed := 0
	for _, path := range termuxMirrorFiles(prefix) {
		rel, _ := filepath.Rel(base, path)
		if filepath.Dir(rel) == "." {
			rel = filepath.Join("default", rel)
		}
		if keep[rel] {
			continue
		}
		if os.Remove(path) == nil {
			removed++
		}
	}
	return removed
}

// selectTermuxMirrors ranks the mirrors once and keeps the best few. It reports whether a
// choice is in place; a failed check leaves the existing configuration alone.
func selectTermuxMirrors(ctx context.Context, prefix string, client *http.Client, emit func(string)) bool {
	if c, ok := readTermuxMirrorChoice(prefix); ok {
		pruneTermuxMirrors(prefix, c.Chosen)
		return true
	}
	mirrors := listTermuxMirrors(prefix)
	if len(mirrors) == 0 {
		return false
	}
	emit(fmt.Sprintf("Finding the fastest Termux mirrors (%d to check)...", len(mirrors)))
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	ranked := rankTermuxMirrors(ctx, client, mirrors, termuxPackageArch())
	if len(ranked) == 0 {
		emit("  No Termux mirror answered; keeping the current mirror list.")
		return false
	}
	if len(ranked) > termuxMirrorsKept {
		ranked = ranked[:termuxMirrorsKept]
	}
	chosen := make([]termuxMirror, 0, len(ranked))
	for _, s := range ranked {
		chosen = append(chosen, s.mirror)
		emit(fmt.Sprintf("  %s (%s): %d ms, %d KiB in %d ms", s.mirror.Name, s.mirror.Group,
			s.latency.Milliseconds(), termuxMirrorSampleSize>>10, s.sample.Milliseconds()))
	}
	if err := applyTermuxMirrorChoice(prefix, chosen); err != nil {
		emit("  Could not apply the mirror choice: " + err.Error())
		return false
	}
	removed := pruneTermuxMirrors(prefix, chosen)
	emit(fmt.Sprintf("Using %d Termux mirrors; removed %d others.", len(chosen), removed))
	return true
}
