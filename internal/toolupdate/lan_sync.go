// Automatic LAN peer-to-peer sync of universal models (STT/TTS/LLMs) and architecture-matched Covey core/APK releases, with XXH64 verification and zero-prompt upgrades between paired devices.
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
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"covey/internal/selfexe"
	"covey/protocol"

	"github.com/cespare/xxhash/v2"
)

// OfferModel describes a universal (architecture-independent) speech or LLM model directory
// that can be copied to any paired Covey device (laptop or Android) over LAN.
type OfferModel struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"` // "speech" (files/speech/<id>) or "model" (STATE/models/<id>)
	Arch    string `json:"arch"` // always "any" for universal models
	Version string `json:"version"`
	Size    int64  `json:"size"`
}

// OfferArtifact describes a Covey release binary or signed Android APK offered over LAN.
// Receivers strictly require OS and Arch to match before downloading or applying.
type OfferArtifact struct {
	Kind    string `json:"kind"` // "apk" or "core"
	OS      string `json:"os"`
	Arch    string `json:"arch"`
	Version string `json:"version"`
	Size    int64  `json:"size"`
	XXH64   string `json:"xxh64"`
}

func (m *Manager) speechModelsDir() string {
	return filepath.Join(filepath.Dir(m.State), "speech")
}

func (m *Manager) genericModelsDir() string {
	return filepath.Join(m.State, "models")
}

func (m *Manager) releasesDir() string {
	return filepath.Join(m.State, "releases")
}

func (m *Manager) modelRoot(kind string) string {
	if kind == "speech" {
		return m.speechModelsDir()
	}
	return m.genericModelsDir()
}

// offerModels lists complete, verified universal model directories on this device.
func (m *Manager) offerModels() []OfferModel {
	var out []OfferModel
	scan := func(kind, root string) {
		entries, err := os.ReadDir(root)
		if err != nil {
			return
		}
		for _, e := range entries {
			if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			dir := filepath.Join(root, e.Name())
			size, version, ok := completeModelDir(dir)
			if !ok {
				continue
			}
			out = append(out, OfferModel{
				ID:      e.Name(),
				Kind:    kind,
				Arch:    "any",
				Version: version,
				Size:    size,
			})
		}
	}
	scan("speech", m.speechModelsDir())
	scan("model", m.genericModelsDir())
	return out
}

func completeModelDir(dir string) (size int64, version string, ok bool) {
	var newest int64
	var files int
	err := filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		name := info.Name()
		if strings.HasSuffix(name, ".part") || strings.HasSuffix(name, ".tmp") {
			return errors.New("incomplete")
		}
		files++
		size += info.Size()
		if mt := info.ModTime().Unix(); mt > newest {
			newest = mt
		}
		return nil
	})
	if err != nil || files == 0 || size == 0 {
		return 0, "", false
	}
	// If a verified marker exists (ParakeetSpeech.kt), use it as the version stamp.
	if b, err := os.ReadFile(filepath.Join(dir, "verified")); err == nil && strings.TrimSpace(string(b)) != "" {
		version = strings.TrimSpace(string(b))
	} else {
		version = fmt.Sprintf("sz:%d", size)
	}
	return size, version, true
}

// ModelBundle builds (or reuses) a tar bundle of a universal model directory and returns its path and XXH64.
func (m *Manager) ModelBundle(kind, id string) (string, string, error) {
	if (kind != "speech" && kind != "model") || !safeModelID(id) {
		return "", "", fmt.Errorf("%w: invalid model id", ErrBadRequest)
	}
	src := filepath.Join(m.modelRoot(kind), id)
	_, ver, ok := completeModelDir(src)
	if !ok {
		return "", "", fmt.Errorf("%w: model not available", ErrBadRequest)
	}
	cacheDir := filepath.Join(m.dir(), "model-bundles")
	_ = os.MkdirAll(cacheDir, 0o700)
	hver := fmt.Sprintf("%016x", xxhash.Sum64String(ver))
	tarPath := filepath.Join(cacheDir, kind+"-"+id+"-"+hver+".tar")
	if b, err := os.ReadFile(tarPath + ".xxh64"); err == nil {
		if _, err := os.Stat(tarPath); err == nil {
			return tarPath, strings.TrimSpace(string(b)), nil
		}
	}
	old, _ := filepath.Glob(filepath.Join(cacheDir, kind+"-"+id+"-*"))
	for _, o := range old {
		_ = os.Remove(o)
	}
	sum, err := writeDirTar(tarPath, src)
	if err != nil {
		_ = os.Remove(tarPath)
		return "", "", err
	}
	_ = os.WriteFile(tarPath+".xxh64", []byte(sum), 0o600)
	return tarPath, sum, nil
}

func safeModelID(id string) bool {
	if id == "" || len(id) > 128 || strings.HasPrefix(id, ".") {
		return false
	}
	for _, r := range id {
		if !strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._-", r) {
			return false
		}
	}
	return true
}

func writeDirTar(tarPath, srcDir string) (string, error) {
	f, err := os.OpenFile(tarPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := xxhash.New()
	tw := tar.NewWriter(io.MultiWriter(f, h))
	err = filepath.Walk(srcDir, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if p == srcDir {
			return nil
		}
		rel, err := filepath.Rel(srcDir, p)
		if err != nil || strings.HasPrefix(rel, "..") {
			return nil
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			return nil
		}
		hdr, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}
		hdr.Name = filepath.ToSlash(rel)
		hdr.Uid, hdr.Gid, hdr.Uname, hdr.Gname = 0, 0, "", ""
		if info.IsDir() {
			hdr.Name += "/"
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			in, err := os.Open(p)
			if err != nil {
				return err
			}
			_, err = io.Copy(tw, in)
			in.Close()
			return err
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if err := tw.Close(); err != nil {
		return "", err
	}
	return fmt.Sprintf("%016x", h.Sum64()), nil
}

func extractDirTar(tarPath, destDir string) error {
	f, err := os.Open(tarPath)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := os.MkdirAll(destDir, 0o700); err != nil {
		return err
	}
	tr := tar.NewReader(f)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		name := strings.TrimSuffix(hdr.Name, "/")
		if !safeRel(name) {
			return fmt.Errorf("unsafe model path %q", hdr.Name)
		}
		dst := filepath.Join(destDir, filepath.FromSlash(name))
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(dst, 0o700); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
				return err
			}
			out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
			if err != nil {
				return err
			}
			if _, err := io.Copy(out, tr); err != nil {
				out.Close()
				return err
			}
			if err := out.Close(); err != nil {
				return err
			}
		}
	}
}

// offerCoveyArtifacts lists signed Android APKs and same-arch Linux covey-core binaries this device can share.
func (m *Manager) offerCoveyArtifacts() []OfferArtifact {
	var out []OfferArtifact
	// 1. Cached signed Android arm64 APK in STATE/releases/covey-arm64-v8a.apk + .json
	if art, _, ok := m.localCoveyArtifact("apk", "android", "arm64"); ok {
		out = append(out, art)
	}
	// 2. Running Linux covey-core binary (same OS/arch)
	if runtime.GOOS == "linux" {
		if art, _, ok := m.localCoveyArtifact("core", runtime.GOOS, runtime.GOARCH); ok {
			out = append(out, art)
		}
	}
	return out
}

func (m *Manager) localCoveyArtifact(kind, osName, arch string) (OfferArtifact, string, bool) {
	if kind == "apk" && osName == "android" && arch == "arm64" {
		apkPath := filepath.Join(m.releasesDir(), "covey-arm64-v8a.apk")
		metaPath := apkPath + ".json"
		if b, err := os.ReadFile(metaPath); err == nil {
			var meta struct {
				Version string `json:"version"`
				XXH64   string `json:"xxh64"`
			}
			if json.Unmarshal(b, &meta) == nil && meta.Version != "" {
				if st, err := os.Stat(apkPath); err == nil && st.Size() > 1<<20 {
					sum := meta.XXH64
					if sum == "" {
						sum, _ = fileXXH64(apkPath)
					}
					if sum != "" {
						return OfferArtifact{
							Kind: "apk", OS: "android", Arch: "arm64",
							Version: meta.Version, Size: st.Size(), XXH64: sum,
						}, apkPath, true
					}
				}
			}
		}
		// On Android, this device can also share its own installed signed base APK.
		if runtime.GOOS == "android" && runtime.GOARCH == "arm64" && protocol.AppVersion != "" {
			if base := androidInstalledAPK(); base != "" {
				if st, err := os.Stat(base); err == nil && st.Size() > 1<<20 {
					if sum, err := fileXXH64(base); err == nil {
						return OfferArtifact{
							Kind: "apk", OS: "android", Arch: "arm64",
							Version: protocol.AppVersion, Size: st.Size(), XXH64: sum,
						}, base, true
					}
				}
			}
		}
		return OfferArtifact{}, "", false
	}
	if kind == "core" && osName == runtime.GOOS && arch == runtime.GOARCH && runtime.GOOS == "linux" && protocol.AppVersion != "" {
		exe, err := selfexe.Path()
		if err != nil {
			return OfferArtifact{}, "", false
		}
		st, err := os.Stat(exe)
		if err != nil || !st.Mode().IsRegular() || st.Size() < 1<<20 {
			return OfferArtifact{}, "", false
		}
		sum, err := fileXXH64(exe)
		if err != nil {
			return OfferArtifact{}, "", false
		}
		return OfferArtifact{
			Kind: "core", OS: runtime.GOOS, Arch: runtime.GOARCH,
			Version: protocol.AppVersion, Size: st.Size(), XXH64: sum,
		}, exe, true
	}
	return OfferArtifact{}, "", false
}

func androidInstalledAPK() string {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/system/bin/pm", "path", "com.termux").Output()
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(out), "\n") {
		if p, ok := strings.CutPrefix(strings.TrimSpace(line), "package:"); ok && strings.HasSuffix(p, "base.apk") {
			return p
		}
	}
	return ""
}

// syncPeerUniversalAndCovey pulls any missing/newer universal models (arch == "any") and
// strictly OS+arch-matched Covey release artifacts (APK on Android, covey-core on Linux) from peer.
func (m *Manager) syncPeerUniversalAndCovey(ctx context.Context, p Peer, o Offer) {
	// 1. Universal models (TTS/STT/LLMs): cross-platform safe when arch == "any".
	for _, om := range o.Models {
		if om.Arch != "any" || !safeModelID(om.ID) || (om.Kind != "speech" && om.Kind != "model") {
			continue
		}
		destDir := filepath.Join(m.modelRoot(om.Kind), om.ID)
		if _, curVer, ok := completeModelDir(destDir); ok && curVer == om.Version {
			continue
		}
		tarPath := filepath.Join(m.dir(), "incoming", "model-"+om.Kind+"-"+om.ID+".tar")
		if err := m.download(ctx, p.ID, "/model/"+om.Kind+"/"+om.ID, tarPath); err != nil {
			_ = os.Remove(tarPath)
			continue
		}
		stage := destDir + ".covey-stage"
		_ = os.RemoveAll(stage)
		if err := extractDirTar(tarPath, stage); err != nil {
			_ = os.Remove(tarPath)
			_ = os.RemoveAll(stage)
			continue
		}
		_ = os.Remove(tarPath)
		backup := destDir + ".covey-old"
		_ = os.RemoveAll(backup)
		_ = os.Rename(destDir, backup)
		if err := os.Rename(stage, destDir); err != nil {
			_ = os.Rename(backup, destDir)
			_ = os.RemoveAll(stage)
			continue
		}
		_ = os.RemoveAll(backup)
	}

	// 2. Covey core / APK: strictly match OS and CPU architecture, and only upgrade newer versions.
	for _, art := range o.Covey {
		if art.OS != runtime.GOOS || art.Arch != runtime.GOARCH {
			continue
		}
		if !newer(art.Version, protocol.AppVersion) {
			continue
		}
		if art.Kind != "apk" && art.Kind != "core" {
			continue
		}
		if m.OnCoveyArtifact == nil {
			continue
		}
		incoming := filepath.Join(m.dir(), "incoming", fmt.Sprintf("covey-%s-%s-%s-%s", art.Kind, art.OS, art.Arch, art.Version))
		if art.Kind == "apk" {
			incoming += ".apk"
		}
		if err := m.download(ctx, p.ID, "/covey/"+art.Kind+"/"+art.OS+"/"+art.Arch, incoming); err != nil {
			_ = os.Remove(incoming)
			continue
		}
		m.OnCoveyArtifact(p, art, incoming)
		break
	}
}

// mountLANSyncRoutes registers the universal model and Covey artifact LAN download endpoints.
func (m *Manager) mountLANSyncRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+Prefix+"/model/{kind}/{id}", func(w http.ResponseWriter, r *http.Request) {
		longWrite(w)
		path, sum, err := m.ModelBundle(r.PathValue("kind"), r.PathValue("id"))
		if err != nil {
			fail(w, code(err), err.Error())
			return
		}
		serveFile(w, r, path, sum)
	})
	mux.HandleFunc("GET "+Prefix+"/covey/{kind}/{os}/{arch}", func(w http.ResponseWriter, r *http.Request) {
		longWrite(w)
		art, path, ok := m.localCoveyArtifact(r.PathValue("kind"), r.PathValue("os"), r.PathValue("arch"))
		if !ok {
			fail(w, http.StatusNotFound, "no matching Covey artifact")
			return
		}
		serveFile(w, r, path, art.XXH64)
	})
}

// repairBrokenTermuxMirror detects stale/404 third-party Termux apt mirrors and switches them
// to Termux's official Cloudflare CDN (packages-cf.termux.dev), keeping a .covey-bak backup.
func repairBrokenTermuxMirror(env []string) bool {
	prefix := envValue(env, "PREFIX")
	if prefix == "" {
		return false
	}
	aptDir := filepath.Join(prefix, "etc", "apt")
	files := []string{filepath.Join(aptDir, "sources.list")}
	extra, _ := filepath.Glob(filepath.Join(aptDir, "sources.list.d", "*.list"))
	files = append(files, extra...)
	repaired := false
	for _, path := range files {
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		lines := strings.Split(string(raw), "\n")
		changed := false
		for i, line := range lines {
			trim := strings.TrimSpace(line)
			if trim == "" || strings.HasPrefix(trim, "#") || !strings.HasPrefix(trim, "deb ") {
				continue
			}
			fields := strings.Fields(trim)
			if len(fields) < 3 {
				continue
			}
			urlIdx := 1
			if strings.HasPrefix(fields[1], "[") {
				for idx := 1; idx < len(fields); idx++ {
					if strings.HasSuffix(fields[idx], "]") {
						urlIdx = idx + 1
						break
					}
				}
			}
			if urlIdx >= len(fields) {
				continue
			}
			u := fields[urlIdx]
			if strings.Contains(u, "packages-cf.termux.dev") || strings.Contains(u, "packages.termux.dev") {
				continue
			}
			var replacement string
			switch {
			case strings.Contains(u, "termux-main"):
				replacement = "https://packages-cf.termux.dev/apt/termux-main"
			case strings.Contains(u, "termux-root"):
				replacement = "https://packages-cf.termux.dev/apt/termux-root"
			case strings.Contains(u, "termux-x11"):
				replacement = "https://packages-cf.termux.dev/apt/termux-x11"
			}
			if replacement != "" {
				fields[urlIdx] = replacement
				lines[i] = strings.Join(fields, " ")
				changed = true
			}
		}
		if changed {
			bak := path + ".covey-bak"
			if _, err := os.Stat(bak); errors.Is(err, os.ErrNotExist) {
				_ = os.WriteFile(bak, raw, 0o600)
			}
			if os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o644) == nil {
				repaired = true
			}
		}
	}
	return repaired
}
