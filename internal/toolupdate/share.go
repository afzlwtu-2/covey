// LAN sharing between paired devices of the same system and architecture: a device offers its tool installations (as tar bundles) and the Termux packages its upgrades downloaded; another device on the same LAN copies what is newer, checks XXH64 after the copy, swaps it in and rolls back if the program does not run.
package toolupdate

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/cespare/xxhash/v2"
)

// Peer is a paired device.
type Peer struct{ ID, Name string }

// PeerSource reaches paired devices over the LAN only (never the relay or the internet).
type PeerSource interface {
	Peers() []Peer
	// Client returns an HTTP client whose requests to https://covey.peer go to the device
	// over a direct LAN connection.
	Client(peerID string) *http.Client
}

// Offer is what a device can give: its shareable installations, kept Termux packages,
// universal models (TTS/STT/LLMs), and architecture-tagged Covey release artifacts.
type Offer struct {
	Registry int             `json:"registry"`
	OS       string          `json:"os"`
	Arch     string          `json:"arch"`
	Home     string          `json:"home"`
	Tools    []OfferTool     `json:"tools"`
	Debs     []Deb           `json:"debs,omitempty"`
	Models   []OfferModel    `json:"models,omitempty"`
	Covey    []OfferArtifact `json:"covey,omitempty"`
}

// OfferTool is one installation on offer.
type OfferTool struct {
	ID      string `json:"id"`
	Version string `json:"version"`
	Kind    string `json:"kind"`
}

// Deb is one kept Termux package file.
type Deb struct {
	Package string `json:"package"`
	Version string `json:"version"`
	Arch    string `json:"arch"`
	File    string `json:"file"`
	Size    int64  `json:"size"`
}

// Offer lists what this device can give (installed, shareable, freshly checked).
func (m *Manager) Offer() Offer {
	o := Offer{Registry: RegistryVersion, OS: runtime.GOOS, Arch: runtime.GOARCH, Home: envValue(m.environ(), "HOME")}
	m.mu.Lock()
	for _, t := range m.status.Tools {
		if shareable(t.Kind) && t.Installed != "" && t.Installed != "?" {
			o.Tools = append(o.Tools, OfferTool{ID: t.ID, Version: t.Installed, Kind: t.Kind})
		}
	}
	m.mu.Unlock()
	o.Debs = listDebs(m.debDir())
	o.Models = m.offerModels()
	o.Covey = m.offerCoveyArtifacts()
	return o
}

// listDebs reads package files named name_version_arch.deb.
func listDebs(dir string) []Deb {
	entries, _ := os.ReadDir(dir)
	var out []Deb
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".deb") {
			continue
		}
		parts := strings.Split(strings.TrimSuffix(name, ".deb"), "_")
		if len(parts) != 3 {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		version := strings.ReplaceAll(parts[1], "%3a", ":")
		out = append(out, Deb{Package: parts[0], Version: version, Arch: parts[2], File: name, Size: info.Size()})
	}
	return out
}

// bundleManifest is the first entry of a bundle.
type bundleManifest struct {
	Tool    string   `json:"tool"`
	Version string   `json:"version"`
	Kind    string   `json:"kind"`
	Paths   []string `json:"paths"` // relative to HOME, the top-level entries swapped in
}

const manifestName = ".covey-bundle.json"
const homeMarker = "$HOME/"

// Bundle builds (or reuses) the tar of a tool's installation and returns its path and XXH64.
func (m *Manager) Bundle(id string) (string, string, error) {
	t, ok := toolByID(id)
	if !ok {
		return "", "", fmt.Errorf("%w: unknown tool", ErrBadRequest)
	}
	var ts ToolStatus
	m.mu.Lock()
	for _, x := range m.status.Tools {
		if x.ID == id {
			ts = x
		}
	}
	m.mu.Unlock()
	if !shareable(ts.Kind) || ts.Installed == "" || ts.Installed == "?" {
		return "", "", fmt.Errorf("%w: %s is not shareable here", ErrBadRequest, t.Name)
	}
	home := envValue(m.environ(), "HOME")
	dir := filepath.Join(m.dir(), "bundles")
	_ = os.MkdirAll(dir, 0o700)
	path := filepath.Join(dir, id+"-"+ts.Installed+".tar")
	if b, err := os.ReadFile(path + ".xxh64"); err == nil {
		if _, err := os.Stat(path); err == nil {
			return path, strings.TrimSpace(string(b)), nil
		}
	}
	// Older bundles of this tool are replaced.
	old, _ := filepath.Glob(filepath.Join(dir, id+"-*"))
	for _, o := range old {
		_ = os.Remove(o)
	}
	var rel []string
	for _, p := range footprint(t, ts.Kind, ts.Path, home) {
		r, err := filepath.Rel(home, p)
		if err != nil || strings.HasPrefix(r, "..") {
			return "", "", fmt.Errorf("%s lives outside HOME (%s); it cannot be shared", t.Name, p)
		}
		if _, err := os.Lstat(p); err == nil {
			rel = append(rel, r)
		}
	}
	sum, err := writeBundle(path, home, bundleManifest{Tool: id, Version: ts.Installed, Kind: ts.Kind, Paths: rel})
	if err != nil {
		_ = os.Remove(path)
		return "", "", err
	}
	_ = os.WriteFile(path+".xxh64", []byte(sum), 0o600)
	return path, sum, nil
}

func writeBundle(path, home string, man bundleManifest) (string, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := xxhash.New()
	tw := tar.NewWriter(io.MultiWriter(f, h))
	mb, _ := json.Marshal(man)
	if err := tw.WriteHeader(&tar.Header{Name: manifestName, Mode: 0o600, Size: int64(len(mb)), Typeflag: tar.TypeReg}); err != nil {
		return "", err
	}
	if _, err := tw.Write(mb); err != nil {
		return "", err
	}
	for _, r := range man.Paths {
		err := filepath.Walk(filepath.Join(home, r), func(p string, info os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(home, p)
			hdr, err := tar.FileInfoHeader(info, "")
			if err != nil {
				return err
			}
			hdr.Name = filepath.ToSlash(rel)
			hdr.Uid, hdr.Gid, hdr.Uname, hdr.Gname = 0, 0, "", ""
			if info.Mode()&os.ModeSymlink != 0 {
				target, err := os.Readlink(p)
				if err != nil {
					return err
				}
				if t, ok := strings.CutPrefix(target, home+"/"); ok {
					target = homeMarker + t // the receiver's HOME may differ
				}
				hdr.Linkname = target
			}
			if info.IsDir() {
				hdr.Name += "/"
			}
			if err := tw.WriteHeader(hdr); err != nil {
				return err
			}
			if info.Mode().IsRegular() {
				src, err := os.Open(p)
				if err != nil {
					return err
				}
				_, err = io.Copy(tw, src)
				src.Close()
				return err
			}
			return nil
		})
		if err != nil {
			return "", err
		}
	}
	if err := tw.Close(); err != nil {
		return "", err
	}
	return fmt.Sprintf("%016x", h.Sum64()), nil
}

// findPeers asks each paired device on the LAN what it offers and marks newer installations,
// and newer Termux packages the device kept (even when this device's own package lists are
// too old to know about them: it may not have refreshed them on a metered network).
func (m *Manager) findPeers(ctx context.Context) {
	env := m.environ()
	type found struct {
		peer    Peer
		version string
		debs    int
	}
	best := map[string]found{}
	for _, p := range m.Peers.Peers() {
		o, err := m.peerOffer(ctx, p.ID)
		if err != nil || o.Registry != RegistryVersion {
			continue
		}
		// Universal models (arch="any") and OS/arch-tagged Covey artifacts sync across any
		// paired LAN peer (for example, a laptop serving a signed arm64 APK or STT model).
		m.syncPeerUniversalAndCovey(ctx, p, o)
		if o.OS != runtime.GOOS || o.Arch != runtime.GOARCH {
			continue
		}
		m.mu.Lock()
		mine := map[string]ToolStatus{}
		for _, t := range m.status.Tools {
			mine[t.ID] = t
		}
		m.mu.Unlock()
		for _, ot := range o.Tools {
			t, ok := mine[ot.ID]
			if !ok || t.Kind != ot.Kind || !newer(ot.Version, t.Installed) || !newer(ot.Version, best[ot.ID].version) {
				continue
			}
			best[ot.ID] = found{peer: p, version: ot.Version}
		}
		if len(o.Debs) == 0 || !m.Android {
			continue
		}
		want := m.wantedDebs(ctx, env, o.Debs)
		if len(want) > best["termux"].debs {
			best["termux"] = found{peer: p, debs: len(want)}
		}
		// A tool installed as a Termux package (codex) comes from its package file.
		for id, t := range mine {
			if t.Kind != KindTermux {
				continue
			}
			reg, _ := toolByID(id)
			pkg := firstNonEmpty(reg.Termux, reg.Bin)
			for _, d := range want {
				if d.Package == pkg && newer(d.Version, best[id].version) {
					best[id] = found{peer: p, version: d.Version}
				}
			}
		}
	}
	m.mu.Lock()
	for i, t := range m.status.Tools {
		f, ok := best[t.ID]
		if !ok {
			m.status.Tools[i].Peer, m.status.Tools[i].PeerID = "", ""
			continue
		}
		m.status.Tools[i].Peer, m.status.Tools[i].PeerID = f.peer.Name, f.peer.ID
		if f.debs > 0 {
			if n := max(t.Packages, f.debs); n != t.Packages || !t.Update {
				m.status.Tools[i].Packages, m.status.Tools[i].Latest = n, plural(n, "package")
			}
		} else {
			m.status.Tools[i].Latest = maxVersion(t.Latest, f.version)
		}
		m.status.Tools[i].Update = true
		if t.State == "current" || t.State == "updated" || t.State == "failed" {
			m.status.Tools[i].State = "available"
		}
	}
	m.mu.Unlock()
	m.save()
}

func maxVersion(a, b string) string {
	if newer(b, a) {
		return b
	}
	return a
}

// peerGet asks a paired device's updates API; every request between Covey devices carries the
// protocol version, and a device answers one without it with 426.
func (m *Manager) peerGet(ctx context.Context, peerID, path string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://covey.peer"+Prefix+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Covey-Version", "1")
	return m.Peers.Client(peerID).Do(req)
}

func (m *Manager) peerOffer(ctx context.Context, peerID string) (Offer, error) {
	// Room to learn the device's current LAN address when the known one is stale.
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	var o Offer
	res, err := m.peerGet(ctx, peerID, "/offer")
	if err != nil {
		return o, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return o, fmt.Errorf("offer: %s", res.Status)
	}
	return o, json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&o)
}

// download copies a file from a peer, checking its XXH64 once the copy is complete.
func (m *Manager) download(ctx context.Context, peerID, path, dest string) error {
	res, err := m.peerGet(ctx, peerID, path)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 512))
		return fmt.Errorf("%s: %s", res.Status, strings.TrimSpace(string(b)))
	}
	want := res.Header.Get("X-Covey-XXH64")
	if want == "" {
		return errors.New("the device sent no checksum")
	}
	_ = os.MkdirAll(filepath.Dir(dest), 0o700)
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, res.Body); err != nil {
		f.Close()
		_ = os.Remove(dest)
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	got, err := fileXXH64(dest)
	if err != nil || got != want {
		_ = os.Remove(dest)
		return fmt.Errorf("checksum mismatch (got %s, want %s)", got, want)
	}
	return nil
}

func fileXXH64(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := xxhash.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return fmt.Sprintf("%016x", h.Sum64()), nil
}

// pull copies a tool's newer installation from a peer on the LAN and swaps it in.
func (m *Manager) pull(ctx context.Context, t Tool, ts ToolStatus) error {
	if t.ID == "termux" || ts.Kind == KindTermux {
		return m.pullDebs(ctx, ts.PeerID, t)
	}
	env := m.environ()
	home := envValue(env, "HOME")
	tarPath := filepath.Join(m.dir(), "incoming", t.ID+".tar")
	defer os.Remove(tarPath)
	if err := m.download(ctx, ts.PeerID, "/bundle/"+t.ID, tarPath); err != nil {
		return err
	}
	// Staging and backup live under HOME: a rename into HOME fails across mount points, and
	// Android mounts Covey's state (/data/user/0/…) apart from HOME (/data/data/…).
	work := filepath.Join(home, ".cache", "covey-toolupdate")
	stage := filepath.Join(work, "stage", t.ID)
	_ = os.RemoveAll(stage)
	defer os.RemoveAll(stage)
	man, err := extractBundle(tarPath, stage, home)
	if err != nil {
		return err
	}
	if man.Tool != t.ID {
		return errors.New("the bundle is for another tool")
	}
	return swapIn(man, stage, home, filepath.Join(work, "backup", t.ID), func() error {
		path := lookPath(env, t.Bin)
		if path == "" {
			return errors.New("the program is missing after the copy")
		}
		out, _ := m.output(ctx, env, path, "--version")
		if v := parseVersion(out); v != man.Version {
			return fmt.Errorf("it reports %q, not %s", strings.TrimSpace(firstLine(out)), man.Version)
		}
		return nil
	})
}

func firstLine(s string) string {
	l, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return l
}

// extractBundle unpacks a bundle into stage, refusing anything that would land outside it or
// link outside HOME.
func extractBundle(tarPath, stage, home string) (bundleManifest, error) {
	var man bundleManifest
	f, err := os.Open(tarPath)
	if err != nil {
		return man, err
	}
	defer f.Close()
	tr := tar.NewReader(f)
	first := true
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return man, err
		}
		if first {
			first = false
			if hdr.Name != manifestName {
				return man, errors.New("not a Covey bundle")
			}
			if err := json.NewDecoder(io.LimitReader(tr, 1<<16)).Decode(&man); err != nil {
				return man, err
			}
			for _, p := range man.Paths {
				if !safeRel(p) {
					return man, fmt.Errorf("unsafe path %q in the bundle", p)
				}
			}
			continue
		}
		name := strings.TrimSuffix(hdr.Name, "/")
		if !safeRel(name) || !underAny(name, man.Paths) {
			return man, fmt.Errorf("unsafe path %q in the bundle", hdr.Name)
		}
		dst := filepath.Join(stage, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return man, err
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(dst, os.FileMode(hdr.Mode).Perm()|0o700); err != nil {
				return man, err
			}
		case tar.TypeReg:
			out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, os.FileMode(hdr.Mode).Perm()|0o600)
			if err != nil {
				return man, err
			}
			if _, err := io.Copy(out, tr); err != nil {
				out.Close()
				return man, err
			}
			if err := out.Close(); err != nil {
				return man, err
			}
		case tar.TypeSymlink:
			target := hdr.Linkname
			if t, ok := strings.CutPrefix(target, homeMarker); ok {
				target = filepath.Join(home, t)
			}
			// A link must stay inside HOME (absolute) or inside the bundle (relative).
			resolved := target
			if !filepath.IsAbs(target) {
				resolved = filepath.Join(home, filepath.Dir(name), target)
			}
			if r, err := filepath.Rel(home, filepath.Clean(resolved)); err != nil || r == ".." || strings.HasPrefix(r, "../") {
				return man, fmt.Errorf("link %q points outside HOME", hdr.Name)
			}
			if err := os.Symlink(target, dst); err != nil {
				return man, err
			}
		default:
			return man, fmt.Errorf("unsupported entry %q", hdr.Name)
		}
	}
	if first {
		return man, errors.New("empty bundle")
	}
	return man, nil
}

func safeRel(p string) bool {
	if p == "" || filepath.IsAbs(p) || strings.Contains(p, "\\") {
		return false
	}
	c := filepath.Clean(filepath.FromSlash(p))
	return c != "." && c != ".." && !strings.HasPrefix(c, "../") && c == filepath.FromSlash(p)
}

func underAny(name string, roots []string) bool {
	for _, r := range roots {
		if name == r || strings.HasPrefix(name, r+"/") {
			return true
		}
	}
	return false
}

// swapIn moves each staged top-level path into HOME, keeping what it replaces in backup until
// verify passes; on any failure everything goes back the way it was.
func swapIn(man bundleManifest, stage, home, backup string, verify func() error) error {
	_ = os.RemoveAll(backup)
	if err := os.MkdirAll(backup, 0o700); err != nil {
		return err
	}
	type moved struct{ dst, bak string }
	var done []moved
	undo := func() {
		for i := len(done) - 1; i >= 0; i-- {
			_ = os.RemoveAll(done[i].dst)
			if done[i].bak != "" {
				_ = os.Rename(done[i].bak, done[i].dst)
			}
		}
	}
	for i, r := range man.Paths {
		src, dst := filepath.Join(stage, r), filepath.Join(home, r)
		if _, err := os.Lstat(src); err != nil {
			continue
		}
		mv := moved{dst: dst}
		if _, err := os.Lstat(dst); err == nil {
			mv.bak = filepath.Join(backup, strconv.Itoa(i))
			if err := os.Rename(dst, mv.bak); err != nil {
				undo()
				return err
			}
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			if mv.bak != "" {
				_ = os.Rename(mv.bak, dst)
			}
			undo()
			return err
		}
		if err := os.Rename(src, dst); err != nil {
			if mv.bak != "" {
				_ = os.Rename(mv.bak, dst)
			}
			undo()
			return err
		}
		done = append(done, mv)
	}
	if err := verify(); err != nil {
		undo()
		return fmt.Errorf("rolled back: %w", err)
	}
	_ = os.RemoveAll(backup)
	return nil
}

// wantedDebs picks the offered packages that are installed here in an older version.
func (m *Manager) wantedDebs(ctx context.Context, env []string, debs []Deb) []Deb {
	var out []Deb
	for _, d := range debs {
		got, err := m.output(ctx, env, "dpkg-query", "-W", "-f=${Version}", d.Package)
		got = strings.TrimSpace(got)
		if err != nil || got == "" {
			continue // not installed here
		}
		if _, err := m.output(ctx, env, "dpkg", "--compare-versions", d.Version, "gt", got); err == nil {
			out = append(out, d)
		}
	}
	return out
}

// pullDebs copies the newer Termux packages a peer kept and installs them together.
func (m *Manager) pullDebs(ctx context.Context, peerID string, t Tool) error {
	o, err := m.peerOffer(ctx, peerID)
	if err != nil {
		return err
	}
	env := m.environ()
	want := m.wantedDebs(ctx, env, o.Debs)
	if t.ID != "termux" {
		pkg := firstNonEmpty(t.Termux, t.Bin)
		var one []Deb
		for _, d := range want {
			if d.Package == pkg {
				one = append(one, d)
			}
		}
		want = one
	}
	if len(want) == 0 {
		return errors.New("nothing newer to copy")
	}
	dir := filepath.Join(m.dir(), "incoming", "debs")
	_ = os.RemoveAll(dir)
	defer os.RemoveAll(dir)
	args := []string{"dpkg", "-i", "--force-confold"}
	for _, d := range want {
		if strings.ContainsAny(d.File, "/\\") || !strings.HasSuffix(d.File, ".deb") {
			return fmt.Errorf("unsafe package name %q", d.File)
		}
		dst := filepath.Join(dir, d.File)
		if err := m.download(ctx, peerID, "/deb/"+d.File, dst); err != nil {
			return fmt.Errorf("%s: %w", d.Package, err)
		}
		args = append(args, dst)
	}
	out, err := m.output(context.WithoutCancel(ctx), append(env, "DEBIAN_FRONTEND=noninteractive"), args...)
	if err != nil {
		return fmt.Errorf("dpkg: %s (the rest waits for an unmetered network)", firstLine(lastLines(out)))
	}
	return nil
}

func lastLines(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return lines[len(lines)-1]
}
