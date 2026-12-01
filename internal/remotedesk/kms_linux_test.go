//go:build linux && !android

package remotedesk

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// Frames cross from the root helper to the agent as JSON with dma-buf
// descriptors attached; check both arrive intact.
func TestKMSMessageCarriesDescriptors(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "s")
	ln, err := net.ListenUnix("unixpacket", &net.UnixAddr{Name: sock, Net: "unixpacket"})
	if err != nil {
		t.Skip("unixpacket sockets unavailable:", err)
	}
	defer ln.Close()
	client, err := net.DialUnix("unixpacket", nil, &net.UnixAddr{Name: sock, Net: "unixpacket"})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	server, err := ln.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	f := kmsFrame{FbID: 7, Width: 1920, Height: 1080, Fourcc: 0x30334241, Modifier: 0x0100000000000008,
		Offsets: []uint32{0, 8355840}, Pitches: []uint32{7680, 960}, FDIndex: []int{0, 0}}
	if err := sendKMS(client, kmsMsg{T: "frame", Frame: &f}, []int{int(r.Fd())}); err != nil {
		t.Fatal(err)
	}
	m, fds, err := recvKMS(server)
	if err != nil {
		t.Fatal(err)
	}
	defer closeFDs(fds)
	if m.T != "frame" || m.Frame == nil || m.Frame.FbID != 7 || m.Frame.Modifier != f.Modifier || len(m.Frame.Pitches) != 2 {
		t.Fatalf("frame = %+v", m.Frame)
	}
	if len(fds) != 1 {
		t.Fatalf("descriptors = %v", fds)
	}
	// The received descriptor is the same pipe.
	if _, err := w.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 1)
	if n, err := unix.Read(fds[0], b); err != nil || n != 1 || b[0] != 'x' {
		t.Fatalf("read through passed descriptor: %d %v", n, err)
	}
}

// Only a Covey core binary may be started as the root helper.
func TestKMSHelperPathRefusesOtherBinaries(t *testing.T) {
	t.Setenv("DEVICEBRIDGE_KMS_HELPER", "")
	exe, _ := os.Executable()
	for _, name := range kmsHelperNames {
		if strings.HasPrefix(filepath.Base(exe), name) {
			t.Skip("running as " + name)
		}
		if _, err := os.Stat(filepath.Join(filepath.Dir(exe), name)); err == nil {
			t.Skip("a " + name + " sits next to the test binary")
		}
	}
	if p, err := kmsHelperPath(); err == nil {
		t.Fatalf("helper path %q accepted for %s", p, exe)
	}
	t.Setenv("DEVICEBRIDGE_KMS_HELPER", "/opt/covey-core")
	if p, err := kmsHelperPath(); err != nil || p != "/opt/covey-core" {
		t.Fatalf("explicit helper = %q, %v", p, err)
	}
}

func TestDmabufCaps(t *testing.T) {
	got := dmabufCaps(kmsFrame{Width: 1920, Height: 1080, Fourcc: 0x30334241, Modifier: 0x0100000000000008}, 60)
	want := "video/x-raw(memory:DMABuf),format=DMA_DRM,drm-format=AB30:0x0100000000000008,width=1920,height=1080,framerate=60/1"
	if got != want {
		t.Fatalf("caps\n got %s\nwant %s", got, want)
	}
}
