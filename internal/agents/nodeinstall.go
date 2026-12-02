package agents

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// A Linux computer or server with no usable Node.js gets a private Node 22 LTS in Covey's tools
// folder, so agents can be installed without the user typing anything and without touching the
// system package manager or needing root. The download is checked against the SHASUMS256.txt
// the Node project publishes next to it (SHA-256 is all upstream publishes; Covey's own
// artifacts use XXH64).

const (
	defaultNodeDist = "https://nodejs.org/dist"
	nodeMajorWanted = 22
	maxNodeArchive  = 300 << 20
)

// nodeArch maps GOARCH to the name Node uses for Linux archives.
func nodeArch(goarch string) string {
	switch goarch {
	case "amd64":
		return "x64"
	case "arm64":
		return "arm64"
	}
	return ""
}

func (m *Manager) nodeDir() string { return filepath.Join(m.ToolsDir(), "node") }

func (m *Manager) nodeBin() string { return filepath.Join(m.nodeDir(), "bin") }

// canInstallNode reports whether Covey can fetch Node itself on this platform.
func (m *Manager) canInstallNode() bool {
	return m.goos() == "linux" && nodeArch(m.goarch()) != ""
}

func (m *Manager) nodeStep() InstallStep {
	return InstallStep{Label: "Download Node.js " + fmt.Sprint(nodeMajorWanted) + " (LTS) into Covey's tools", Do: func(ctx context.Context, log io.Writer) error {
		return installNode(ctx, m.opts.NodeDist, nodeArch(m.goarch()), m.nodeDir(), log)
	}}
}

type nodeRelease struct {
	Version string `json:"version"`
	LTS     any    `json:"lts"`
}

func installNode(ctx context.Context, dist, arch, dest string, log io.Writer) error {
	if dist == "" {
		dist = defaultNodeDist
	}
	dist = strings.TrimSuffix(dist, "/")
	var index []nodeRelease
	if err := getJSON(ctx, dist+"/index.json", &index); err != nil {
		return fmt.Errorf("Node.js release list: %w", err)
	}
	version := ""
	for _, r := range index { // newest first
		if strings.HasPrefix(r.Version, fmt.Sprintf("v%d.", nodeMajorWanted)) && r.LTS != false && r.LTS != nil {
			version = r.Version
			break
		}
	}
	if version == "" {
		return fmt.Errorf("no Node.js %d LTS release listed", nodeMajorWanted)
	}
	name := fmt.Sprintf("node-%s-linux-%s.tar.gz", version, arch)
	fmt.Fprintf(log, "Node.js %s (%s)\n", version, name)
	sums, err := getText(ctx, dist+"/"+version+"/SHASUMS256.txt")
	if err != nil {
		return fmt.Errorf("Node.js checksums: %w", err)
	}
	want := ""
	for _, line := range strings.Split(sums, "\n") {
		if f := strings.Fields(line); len(f) == 2 && f[1] == name {
			want = strings.ToLower(f[0])
		}
	}
	if len(want) != 64 {
		return fmt.Errorf("no checksum published for %s", name)
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".node-*.tar.gz")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, dist+"/"+version+"/"+name, nil)
	if err != nil {
		return err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		tmp.Close()
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		tmp.Close()
		return fmt.Errorf("download answered HTTP %d", res.StatusCode)
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(res.Body, maxNodeArchive+1))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if n > maxNodeArchive {
		return errors.New("Node.js archive is larger than expected")
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		return errors.New("Node.js download does not match its published checksum")
	}
	fresh := dest + ".new"
	_ = os.RemoveAll(fresh)
	if err := extractTarGz(tmp.Name(), fresh); err != nil {
		_ = os.RemoveAll(fresh)
		return err
	}
	if _, err := os.Stat(filepath.Join(fresh, "bin", "node")); err != nil {
		_ = os.RemoveAll(fresh)
		return errors.New("the Node.js archive has no bin/node")
	}
	_ = os.RemoveAll(dest)
	if err := os.Rename(fresh, dest); err != nil {
		return err
	}
	fmt.Fprintf(log, "Installed Node.js %s in %s\n", version, dest)
	return nil
}

func getJSON(ctx context.Context, url string, out any) error {
	body, err := getBytes(ctx, url, 8<<20)
	if err != nil {
		return err
	}
	return json.Unmarshal(body, out)
}

func getText(ctx context.Context, url string) (string, error) {
	b, err := getBytes(ctx, url, 1<<20)
	return string(b), err
}

func getBytes(ctx context.Context, url string, max int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", res.StatusCode)
	}
	return io.ReadAll(io.LimitReader(res.Body, max))
}

// extractTarGz unpacks a Node archive into dest, dropping its single top folder. Paths and
// links that would leave dest are refused.
func extractTarGz(archive, dest string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	root, err := filepath.Abs(dest)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return err
	}
	inside := func(p string) bool { return p == root || strings.HasPrefix(p, root+string(os.PathSeparator)) }
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		_, rel, _ := strings.Cut(strings.TrimPrefix(h.Name, "./"), "/")
		if rel == "" {
			continue
		}
		target := filepath.Join(root, filepath.FromSlash(rel))
		if !inside(target) {
			return fmt.Errorf("archive path escapes the folder: %s", h.Name)
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(h.Mode)&0o755|0o600)
			if err != nil {
				return err
			}
			_, cerr := io.Copy(out, tr)
			if err := out.Close(); cerr == nil {
				cerr = err
			}
			if cerr != nil {
				return cerr
			}
		case tar.TypeSymlink:
			link := h.Linkname
			resolved := link
			if !filepath.IsAbs(link) {
				resolved = filepath.Join(filepath.Dir(target), link)
			}
			if filepath.IsAbs(link) || !inside(resolved) {
				return fmt.Errorf("archive link leaves the folder: %s", h.Name)
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			_ = os.Remove(target)
			if err := os.Symlink(link, target); err != nil {
				return err
			}
		default:
			// Nothing else is in a Node release; ignore device nodes and the like.
		}
	}
}
