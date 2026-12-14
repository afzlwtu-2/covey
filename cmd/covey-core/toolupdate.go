// Coding-agent CLI updates in the Covey agent: the updater with the agents' own environment, chats kept from updating their CLI, a LAN-only path to paired devices for copying newer installations, and its API mounted beside the chat API.
package main

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"covey/internal/agentchat"
	"covey/internal/netgw"
	"covey/internal/storage"
	"covey/internal/toolupdate"
)

// newToolUpdater creates the updater; it shares the chats' launcher environment and leaves a
// tool alone while a chat runs on it.
func newToolUpdater(state string, chats *agentchat.Manager) *toolupdate.Manager {
	l := chats.Launcher
	tu := toolupdate.New(state, l.Environ, l.Shell)
	tu.Busy = func(tool string) bool {
		for _, s := range chats.List() {
			if s.Live && (s.Provider == tool || strings.HasPrefix(s.Provider, tool+"-")) {
				return true
			}
		}
		return false
	}
	tu.OnCoveyArtifact = func(peer toolupdate.Peer, art toolupdate.OfferArtifact, filePath string) {
		applyLANCoveyArtifact(state, chats, peer, art, filePath)
	}
	return tu
}

// applyLANCoveyArtifact stages a verified Covey APK (Android) or covey-core (Linux) fetched
// from a paired LAN peer, caches it for forwarding to other devices, and upgrades safely.
func applyLANCoveyArtifact(state string, chats *agentchat.Manager, peer toolupdate.Peer, art toolupdate.OfferArtifact, filePath string) {
	defer os.Remove(filePath)
	if art.OS != runtime.GOOS || art.Arch != runtime.GOARCH {
		return
	}
	if art.Kind == "apk" && runtime.GOOS == "android" {
		// Basic APK archive integrity check before staging or installing.
		zr, err := zip.OpenReader(filePath)
		if err != nil {
			return
		}
		hasManifest := false
		for _, f := range zr.File {
			if f.Name == "AndroidManifest.xml" {
				hasManifest = true
				break
			}
		}
		_ = zr.Close()
		if !hasManifest {
			return
		}
		// Cache in STATE/releases so this phone can also pass the APK to other phones on LAN.
		relDir := filepath.Join(state, "releases")
		_ = os.MkdirAll(relDir, 0o700)
		cachedAPK := filepath.Join(relDir, "covey-arm64-v8a.apk")
		if copyFileAtomic(filePath, cachedAPK, 0o600) == nil {
			meta, _ := json.Marshal(map[string]any{"version": art.Version, "xxh64": art.XXH64, "peer": peer.Name})
			_ = os.WriteFile(cachedAPK+".json", meta, 0o600)
		}
		// Avoid interrupting an active chat; wait briefly if busy.
		for _, s := range chats.List() {
			if s.Status == agentchat.StatusWorking || s.Status == agentchat.StatusStarting || s.Status == agentchat.StatusWaiting {
				return
			}
		}
		// Try silent in-place upgrade via shudo (Root/Shizuku/Local ADB) — Android itself
		// enforces identical signing certificate on `pm install -r`.
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if shudo, err := exec.LookPath("shudo"); err == nil {
			_ = exec.CommandContext(ctx, shudo, "pm", "install", "-r", cachedAPK).Run()
			return
		}
		// Standard fallback: stage in Downloads so the user can tap once if needed.
		dl := filepath.Join("/sdcard/Download", fmt.Sprintf("covey-%s.apk", art.Version))
		_ = copyFileAtomic(cachedAPK, dl, 0o644)
		return
	}
	if art.Kind == "core" && runtime.GOOS == "linux" {
		if err := os.Chmod(filePath, 0o755); err != nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		out, err := exec.CommandContext(ctx, filePath, "--version").Output()
		cancel()
		if err != nil || !strings.Contains(string(out), art.Version) {
			return
		}
		for _, s := range chats.List() {
			if s.Status == agentchat.StatusWorking || s.Status == agentchat.StatusStarting || s.Status == agentchat.StatusWaiting {
				return
			}
		}
		target := filepath.Join(state, "bin", "covey-core")
		if copyFileAtomic(filePath, target, 0o755) == nil {
			fmt.Fprintf(os.Stderr, "{\"lan_core_updated\":\"%s\",\"from\":\"%s\"}\n", art.Version, peer.Name)
		}
	}
}

func copyFileAtomic(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".covey-lan-*")
	if err != nil {
		return err
	}
	_, err = io.Copy(tmp, in)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp.Name(), mode)
	}
	if err == nil {
		err = os.Rename(tmp.Name(), dst)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}

// lanPeers reaches paired devices over direct LAN connections only: copies of large
// installations never go over the relay or the internet.
type lanPeers struct {
	store *storage.Store
	dial  alertPeerDialer
	// learn finds a peer's current LAN address another way (its device record over the relay,
	// a few hundred bytes) when its known ones fail: an agent listens on a new port after a
	// restart, and a phone that is the hotspot does not hear the others' LAN announcements.
	learn func(peerID string)
}

func (p lanPeers) Peers() []toolupdate.Peer {
	list, err := p.store.Peers()
	if err != nil {
		return nil
	}
	var out []toolupdate.Peer
	for _, peer := range list {
		if peer.Status == "paired" {
			out = append(out, toolupdate.Peer{ID: peer.ID, Name: peer.Name})
		}
	}
	return out
}

func (p lanPeers) Client(peerID string) *http.Client {
	return &http.Client{Transport: &http.Transport{
		DialTLSContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			ctx = netgw.WithFeature(ctx, "tools")
			conn, err := p.dial(ctx, peerID)
			if err == nil || p.learn == nil || ctx.Err() != nil || errors.Is(err, netgw.ErrBlocked) {
				return conn, err
			}
			p.learn(peerID)
			return p.dial(ctx, peerID)
		},
		ResponseHeaderTimeout: 10 * time.Minute, // a large bundle is built before it is sent
		DisableKeepAlives:     true,
	}}
}
