//go:build linux && !android

package linuxtray

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

// privateBus starts a dbus-daemon for the test and returns its address.
func privateBus(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("dbus-daemon"); err != nil {
		t.Skip("dbus-daemon is not installed")
	}
	cmd := exec.Command("dbus-daemon", "--session", "--nofork", "--print-address")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(line)
}

func connect(t *testing.T, addr string) *dbus.Conn {
	t.Helper()
	conn, err := dbus.Connect(addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

type fakeWatcher struct{ registered chan string }

func (w fakeWatcher) RegisterStatusNotifierItem(service string) *dbus.Error {
	w.registered <- service
	return nil
}

func TestTrayRegistersAndServesMenu(t *testing.T) {
	addr := privateBus(t)
	host := connect(t, addr)
	app := connect(t, addr)

	tray, err := New(app, "covey", "Covey")
	if err != nil {
		t.Fatal(err)
	}
	clicked := make(chan string, 4)
	opened := make(chan struct{}, 4)
	tray.OnMenuOpen = func() { opened <- struct{}{} }
	tray.SetMenu([]*Item{
		{Label: "Covey · agent running"},
		{Label: "Open Covey", OnClick: func() { clicked <- "open" }},
		Separator(),
		{Label: "Phone", Children: []*Item{
			{Label: "Send files…", OnClick: func() { clicked <- "send" }},
		}},
		{Label: "Login", Check: true, Checked: true, OnClick: func() {}},
	})

	// A host that starts after the tray still receives the registration.
	stop := make(chan struct{})
	defer close(stop)
	go func() { _ = tray.Run(stop) }()
	time.Sleep(100 * time.Millisecond)
	w := fakeWatcher{registered: make(chan string, 2)}
	if err := host.Export(w, watcherPath, watcherIface); err != nil {
		t.Fatal(err)
	}
	if _, err := host.RequestName(watcherName, dbus.NameFlagDoNotQueue); err != nil {
		t.Fatal(err)
	}
	var service string
	select {
	case service = <-w.registered:
	case <-time.After(3 * time.Second):
		t.Fatal("the tray did not register with the watcher")
	}
	if !strings.HasPrefix(service, "org.kde.StatusNotifierItem-") {
		t.Fatalf("registered %q", service)
	}

	item := host.Object(service, itemPath)
	var status, menu dbus.Variant
	if err := item.Call("org.freedesktop.DBus.Properties.Get", 0, itemIface, "Status").Store(&status); err != nil {
		t.Fatal(err)
	}
	if status.Value() != StatusActive {
		t.Fatalf("status %v", status.Value())
	}
	if err := item.Call("org.freedesktop.DBus.Properties.Get", 0, itemIface, "Menu").Store(&menu); err != nil {
		t.Fatal(err)
	}
	var pix dbus.Variant
	if err := item.Call("org.freedesktop.DBus.Properties.Get", 0, itemIface, "IconPixmap").Store(&pix); err != nil {
		t.Fatal(err)
	}
	if sig := pix.Signature().String(); sig != "a(iiay)" {
		t.Fatalf("IconPixmap signature %s", sig)
	}

	m := host.Object(service, menu.Value().(dbus.ObjectPath))
	call := m.Call(menuIface+".GetLayout", 0, int32(0), int32(-1), []string{})
	if call.Err != nil {
		t.Fatal(call.Err)
	}
	var rev uint32
	var root layout
	if err := call.Store(&rev, &root); err != nil {
		t.Fatal(err)
	}
	if len(root.Children) != 5 {
		t.Fatalf("root has %d children", len(root.Children))
	}
	labels := map[string]int32{}
	var walk func(l layout)
	walk = func(l layout) {
		if v, ok := l.Props["label"]; ok {
			labels[v.Value().(string)] = l.ID
		}
		for _, c := range l.Children {
			var child layout
			if err := dbus.Store([]any{c.Value()}, &child); err != nil {
				t.Fatal(err)
			}
			walk(child)
		}
	}
	walk(root)
	if _, ok := labels["Send files…"]; !ok {
		t.Fatalf("submenu missing: %v", labels)
	}
	var enabled dbus.Variant
	if err := m.Call(menuIface+".GetProperty", 0, labels["Covey · agent running"], "enabled").Store(&enabled); err != nil {
		t.Fatal(err)
	}
	if enabled.Value() != false {
		t.Fatal("a label without an action should be disabled")
	}

	if err := m.Call(menuIface+".AboutToShow", 0, int32(0)).Err; err != nil {
		t.Fatal(err)
	}
	select {
	case <-opened:
	case <-time.After(2 * time.Second):
		t.Fatal("AboutToShow did not reach OnMenuOpen")
	}
	if err := m.Call(menuIface+".Event", 0, labels["Send files…"], "clicked", dbus.MakeVariant(""), uint32(0)).Err; err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-clicked:
		if got != "send" {
			t.Fatalf("clicked %s", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("click did not run")
	}

	tray.SetStatus(StatusAttend)
	if err := item.Call("org.freedesktop.DBus.Properties.Get", 0, itemIface, "Status").Store(&status); err != nil {
		t.Fatal(err)
	}
	if status.Value() != StatusAttend {
		t.Fatalf("status %v", status.Value())
	}
}

func TestIconPixmapsAreARGB(t *testing.T) {
	for _, attention := range []bool{false, true} {
		maps := iconPixmaps(attention)
		if len(maps) != 6 {
			t.Fatalf("%d pixmaps", len(maps))
		}
		for _, p := range maps {
			if int(p.W*p.H*4) != len(p.Data) {
				t.Fatalf("%dx%d with %d bytes", p.W, p.H, len(p.Data))
			}
		}
		// Monochrome mark; only the attention badge has color.
		p := maps[len(maps)-1]
		bx := int((badgeX - markLeft) / markSpan * float64(p.W))
		by := int((badgeY - markTop) / markSpan * float64(p.H))
		i := (int(p.W)*by + bx) * 4
		red := p.Data[i] == 0xFF && p.Data[i+1] == 0xDA && p.Data[i+2] == 0x44
		if red != attention {
			t.Fatalf("attention=%v but badge=%v", attention, red)
		}
		lit := 0
		for j := 0; j < len(p.Data); j += 4 {
			a, r, g, b := p.Data[j], p.Data[j+1], p.Data[j+2], p.Data[j+3]
			if a == 0 || r == 0xDA {
				continue
			}
			lit++
			if r != g || g != b {
				t.Fatalf("pixel %d is not gray: %02x%02x%02x", j/4, r, g, b)
			}
		}
		if lit < int(p.W*p.H)/12 {
			t.Fatalf("only %d pixels drawn", lit)
		}
	}
	_ = os.Getpid()
}

func TestSymbolicIconsInstall(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	root := installSymbolicIcons()
	if root == "" {
		t.Fatal("not installed")
	}
	for _, name := range []string{SymbolicIcon, SymbolicAttentionIcon} {
		data, err := os.ReadFile(filepath.Join(root, "hicolor", "scalable", "apps", name+".svg"))
		if err != nil || !strings.Contains(string(data), "ColorScheme-Text") || !strings.Contains(string(data), "M38 45L48 54L38 63 M56 63H69") {
			t.Fatalf("%s: %v\n%s", name, err, data)
		}
		if strings.Contains(string(data), "error") != (name == SymbolicAttentionIcon) {
			t.Fatalf("%s badge mismatch", name)
		}
	}
}
