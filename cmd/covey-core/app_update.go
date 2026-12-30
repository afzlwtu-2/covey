package main

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	gwsocket "covey/internal/netgw/socket"
	"covey/internal/selfexe"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/cespare/xxhash/v2"
)

// The Linux desktop app updates itself from the same GitHub releases as the
// Android app: the bundle archive is checked against CHECKSUMS.xxh64 and
// replaces the installed bundle directory in one rename.
const (
	updateRepo          = "afzlwtu-2/covey"
	updateChecksumLimit = 128 << 10
	updateNotesLimit    = 512 << 10
	updateBundleLimit   = 512 << 20
	updateUnpackLimit   = 1 << 30
	updateBundleRoot    = "covey" // archive folder and app executable
)

var (
	updateBase        = "https://github.com/" + updateRepo
	updateRawBase     = "https://raw.githubusercontent.com/" + updateRepo
	updateChecksumRow = regexp.MustCompile(`^([0-9a-fA-F]{16}) [ *](\S+)$`)
	updateVersionRow  = regexp.MustCompile(`^\d+(\.\d+){1,3}$`)
)

type linuxRelease struct {
	Version   string `json:"version"`
	Asset     string `json:"asset"`
	XXH64     string `json:"xxh64"`
	Bytes     int64  `json:"bytes"`
	Changelog string `json:"changelog,omitempty"`
}

type updateCheck struct {
	Installed   string        `json:"installed"`
	Build       string        `json:"build,omitempty"`
	Dir         string        `json:"dir"`
	Available   *linuxRelease `json:"available,omitempty"`
	Installable bool          `json:"installable"`
	Reason      string        `json:"reason,omitempty"`
}

// appUpdateCommand: app-update check|install --dir BUNDLE [--version V] [--agent]
func appUpdateCommand(state string, args []string) error {
	if len(args) < 2 || (args[1] != "check" && args[1] != "install") {
		return errors.New("app-update check|install --dir BUNDLE_DIR [--version VERSION] [--agent]")
	}
	fs := flag.NewFlagSet("app-update", flag.ContinueOnError)
	dir := fs.String("dir", "", "installed Covey bundle directory (holds data/flutter_assets/version.json)")
	version := fs.String("version", "", "release to install (default: the latest)")
	agent := fs.Bool("agent", false, "also replace the agent service binaries in STATE/bin and restart the service")
	if err := fs.Parse(args[2:]); err != nil {
		return err
	}
	if *dir == "" {
		exe, err := selfexe.Path()
		if err != nil {
			return err
		}
		*dir = filepath.Dir(exe)
	}
	abs, err := filepath.Abs(*dir)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	client := gwsocket.HTTPClient(15 * time.Minute)
	check, err := checkLinuxUpdate(ctx, client, filepath.Clean(abs), *version)
	if err != nil {
		return err
	}
	if args[1] == "check" {
		return output(check)
	}
	if check.Available == nil {
		return errors.New("Covey " + check.Installed + " is already the newest release")
	}
	if !check.Installable {
		return errors.New(check.Reason)
	}
	if err := installLinuxBundle(ctx, client, check.Dir, *check.Available); err != nil {
		return err
	}
	result := map[string]any{"installed": check.Available.Version, "dir": check.Dir, "previous": check.Dir + ".previous"}
	if *agent {
		updated, err := refreshAgentBinaries(state, check.Dir)
		if err != nil {
			result["agent_error"] = err.Error()
		} else {
			result["agent_updated"] = updated
		}
	}
	return output(result)
}

func checkLinuxUpdate(ctx context.Context, client *http.Client, dir, want string) (*updateCheck, error) {
	installed, build := bundleVersion(dir)
	check := &updateCheck{Installed: installed, Build: build, Dir: dir}
	if want == "" {
		latest, err := latestReleaseVersion(ctx, client)
		if err != nil {
			return nil, err
		}
		want = latest
	} else if !updateVersionRow.MatchString(want) {
		return nil, errors.New("invalid version")
	}
	if compareVersions(want, installed) <= 0 {
		return check, nil
	}
	asset, err := linuxBundleAsset(runtime.GOARCH)
	if err != nil {
		return nil, err
	}
	sum, err := releaseChecksum(ctx, client, want, asset)
	if err != nil {
		return nil, err
	}
	size, err := releaseAssetSize(ctx, client, want, asset)
	if err != nil {
		return nil, err
	}
	check.Available = &linuxRelease{Version: want, Asset: asset, XXH64: sum, Bytes: size, Changelog: releaseNotes(ctx, client, want)}
	check.Installable, check.Reason = bundleInstallable(dir)
	return check, nil
}

// bundleVersion reads the version Flutter writes into every bundle.
func bundleVersion(dir string) (string, string) {
	data, err := os.ReadFile(filepath.Join(dir, "data", "flutter_assets", "version.json"))
	if err != nil {
		return "0", ""
	}
	var v struct {
		Version string `json:"version"`
		Build   string `json:"build_number"`
	}
	if json.Unmarshal(data, &v) != nil || !updateVersionRow.MatchString(v.Version) {
		return "0", ""
	}
	return v.Version, v.Build
}

func bundleInstallable(dir string) (bool, string) {
	if _, err := os.Stat(filepath.Join(dir, updateBundleRoot)); err != nil {
		return false, "This folder is not a Covey bundle; download the release from GitHub instead."
	}
	slashed := filepath.ToSlash(dir)
	if strings.Contains(slashed, "/build/linux/") {
		return false, "This is a development build; rebuild it from source instead."
	}
	probe, err := os.MkdirTemp(filepath.Dir(dir), ".covey-update-probe-")
	if err != nil {
		return false, "Covey cannot write to " + filepath.Dir(dir) + "; update it with the tool that installed it."
	}
	_ = os.Remove(probe)
	return true, ""
}

func linuxBundleAsset(goarch string) (string, error) {
	switch goarch {
	case "amd64":
		return "covey-linux-x86_64.tar.gz", nil
	case "arm64":
		return "covey-linux-arm64.tar.gz", nil
	}
	return "", errors.New("no Covey Linux release for " + goarch)
}

func noRedirect(client *http.Client) *http.Client {
	c := *client
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &c
}

func latestReleaseVersion(ctx context.Context, client *http.Client) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, updateBase+"/releases/latest", nil)
	if err != nil {
		return "", err
	}
	resp, err := noRedirect(client).Do(req)
	if err != nil {
		return "", fmt.Errorf("could not reach GitHub Releases: %w", err)
	}
	resp.Body.Close()
	loc, err := url.Parse(resp.Header.Get("Location"))
	if err != nil || resp.StatusCode/100 != 3 {
		return "", fmt.Errorf("GitHub Releases answered %s", resp.Status)
	}
	tag := path.Base(loc.Path)
	version := strings.TrimPrefix(tag, "v")
	if !strings.HasPrefix(tag, "v") || !updateVersionRow.MatchString(version) {
		return "", errors.New("the latest release has an unexpected tag " + tag)
	}
	return version, nil
}

func releaseAssetURL(version, name string) string {
	return updateBase + "/releases/download/v" + version + "/" + name
}

func getBounded(ctx context.Context, client *http.Client, address string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s answered %s", address, resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New(address + " is larger than expected")
	}
	return data, nil
}

func releaseChecksum(ctx context.Context, client *http.Client, version, asset string) (string, error) {
	data, err := getBounded(ctx, client, releaseAssetURL(version, "CHECKSUMS.xxh64"), updateChecksumLimit)
	if err != nil {
		return "", err
	}
	return checksumFor(string(data), asset)
}

func checksumFor(listing, asset string) (string, error) {
	sc := bufio.NewScanner(strings.NewReader(listing))
	for sc.Scan() {
		m := updateChecksumRow.FindStringSubmatch(strings.TrimRight(sc.Text(), "\r"))
		if m != nil && m[2] == asset {
			return strings.ToLower(m[1]), nil
		}
	}
	return "", errors.New("the release lists no checksum for " + asset)
}

func releaseAssetSize(ctx context.Context, client *http.Client, version, asset string) (int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, releaseAssetURL(version, asset), nil)
	if err != nil {
		return 0, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("%s: %s", asset, resp.Status)
	}
	return resp.ContentLength, nil
}

func releaseNotes(ctx context.Context, client *http.Client, version string) string {
	data, err := getBounded(ctx, client, updateRawBase+"/v"+version+"/app/assets/CHANGELOG.md", updateNotesLimit)
	if err != nil {
		return ""
	}
	return string(data)
}

func compareVersions(a, b string) int {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := range max(len(pa), len(pb)) {
		var x, y int
		if i < len(pa) {
			x, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			y, _ = strconv.Atoi(pb[i])
		}
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	return 0
}

// installLinuxBundle downloads and verifies the archive, unpacks it next to
// the installed bundle and swaps the two directories. The previous bundle
// stays at DIR.previous until the next update.
func installLinuxBundle(ctx context.Context, client *http.Client, dir string, release linuxRelease) error {
	work, err := os.MkdirTemp(filepath.Dir(dir), ".covey-update-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	archive := filepath.Join(work, release.Asset)
	if err := downloadVerified(ctx, client, releaseAssetURL(release.Version, release.Asset), archive, release.XXH64); err != nil {
		return err
	}
	unpacked := filepath.Join(work, "unpacked")
	if err := unpackBundle(archive, unpacked); err != nil {
		return err
	}
	staged := filepath.Join(unpacked, updateBundleRoot)
	if v, _ := bundleVersion(staged); v != release.Version {
		return fmt.Errorf("the downloaded bundle reports version %s, expected %s", v, release.Version)
	}
	return swapBundle(dir, staged)
}

func downloadVerified(ctx context.Context, client *http.Client, address, dest, want string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download answered %s", resp.Status)
	}
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	h := xxhash.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, updateBundleLimit+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if n > updateBundleLimit {
		return errors.New("the download is larger than expected")
	}
	if got := fmt.Sprintf("%016x", h.Sum64()); got != want {
		return fmt.Errorf("the download failed XXH64 verification (%s, expected %s)", got, want)
	}
	return nil
}

// unpackBundle extracts only directories and regular files under the bundle
// root; any other entry or a path that leaves the root fails the update.
func unpackBundle(archive, dest string) error {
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
	tr := tar.NewReader(gz)
	var total int64
	root, err := os.OpenRoot(filepath.Dir(dest))
	if err != nil {
		return err
	}
	defer root.Close()
	base := filepath.Base(dest)
	if err := root.Mkdir(base, 0o755); err != nil {
		return err
	}
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		name := path.Clean(strings.TrimPrefix(hdr.Name, "./"))
		if name != updateBundleRoot && !strings.HasPrefix(name, updateBundleRoot+"/") {
			return errors.New("unexpected archive entry " + hdr.Name)
		}
		if !filepath.IsLocal(name) {
			return errors.New("unsafe archive entry " + hdr.Name)
		}
		target := filepath.Join(base, filepath.FromSlash(name))
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := root.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			total += hdr.Size
			if total > updateUnpackLimit {
				return errors.New("the archive unpacks larger than expected")
			}
			if err := root.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			mode := os.FileMode(0o644)
			if hdr.Mode&0o111 != 0 {
				mode = 0o755
			}
			out, err := root.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
			if err != nil {
				return err
			}
			_, err = io.Copy(out, io.LimitReader(tr, hdr.Size))
			if cerr := out.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return err
			}
		default:
			return errors.New("unsupported archive entry " + hdr.Name)
		}
	}
	return nil
}

func swapBundle(dir, staged string) error {
	previous := dir + ".previous"
	if err := os.RemoveAll(previous); err != nil {
		return err
	}
	if err := os.Rename(dir, previous); err != nil {
		return err
	}
	if err := os.Rename(staged, dir); err != nil {
		if rerr := os.Rename(previous, dir); rerr != nil {
			return fmt.Errorf("%w; the previous bundle is at %s", err, previous)
		}
		return err
	}
	return nil
}

// refreshAgentBinaries replaces STATE/bin/covey-core, where
// the Linux agent service runs from, with the new bundle's copies and
// restarts the service if it is running.
func refreshAgentBinaries(state, bundle string) ([]string, error) {
	bin := filepath.Join(state, "bin")
	var updated []string
	for _, name := range []string{"covey-core"} {
		dest := filepath.Join(bin, name)
		if _, err := os.Stat(dest); err != nil {
			continue
		}
		data, err := os.ReadFile(filepath.Join(bundle, name))
		if err != nil {
			return updated, err
		}
		tmp, err := os.CreateTemp(bin, "."+name+"-")
		if err != nil {
			return updated, err
		}
		_, err = tmp.Write(data)
		if cerr := tmp.Close(); err == nil {
			err = cerr
		}
		if err == nil {
			err = os.Chmod(tmp.Name(), 0o755)
		}
		if err == nil {
			err = os.Rename(tmp.Name(), dest)
		}
		if err != nil {
			_ = os.Remove(tmp.Name())
			return updated, err
		}
		updated = append(updated, name)
	}
	if len(updated) > 0 {
		// The user is updating from the app: migrate with the new binary now, in the foreground,
		// so the restarted service finds nothing left to do.
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		out, err := exec.CommandContext(ctx, filepath.Join(bin, "covey-core"), "--state", state, "migrate").CombinedOutput()
		cancel()
		if err != nil {
			// The restarted service retries any step left over.
			fmt.Fprintf(os.Stderr, "migrate with the new agent: %v: %s\n", err, strings.TrimSpace(string(out)))
		}
	}
	if len(updated) > 0 && unitActive() {
		if err := exec.Command("systemctl", "--user", "try-restart", agentUnit).Run(); err != nil {
			return updated, fmt.Errorf("restart %s: %w", agentUnit, err)
		}
	}
	return updated, nil
}
