//go:build linux && !android

package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"covey/internal/linuxtray"
	"covey/internal/storage"
	"covey/protocol"

	"github.com/godbus/dbus/v5"
)

// The desktop app's GApplication ID and the D-Bus name of the running tray.
const (
	appBusName  = "com.afzaltahir.covey"
	appBusPath  = "/com/afzaltahir/covey"
	trayBusName = "com.afzaltahir.covey.Tray"
	trayBusPath = "/com/afzaltahir/covey/Tray"
	trayAutorun = "covey-tray.desktop"
)

type trayPeer struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
}

type trayText struct {
	ID       string `json:"id"`
	PeerName string `json:"peer_name"`
	Text     string `json:"text"`
	Received int64  `json:"received_unix"`
}

type trayModel struct {
	peers   []trayPeer
	pending []trayPeer
	agent   string
	texts   []trayText
	login   bool
	waiting []attentionEntry // chats that need the owner (attention.go)
}

type trayApp struct {
	state, self, app string
	conn             *dbus.Conn
	tray             *linuxtray.Tray
	mu               sync.Mutex
	last             string
	refreshing       bool
	quit             chan struct{}
	quitOnce         sync.Once
	// waitingKeys are the chats the tray last showed as waiting, so only a new one blinks.
	waitingKeys map[string]bool
}

// trayCommand: tray [run] [--app PATH] | tray autostart on|off|status | tray status | tray quit
func trayCommand(state string, args []string) error {
	fs := flag.NewFlagSet("tray", flag.ContinueOnError)
	appPath := fs.String("app", "", "Covey desktop app executable (default: next to covey-core)")
	// Flags may follow the positional words ("autostart on --app PATH").
	var words []string
	for {
		if err := fs.Parse(args); err != nil {
			return err
		}
		if fs.NArg() == 0 {
			break
		}
		words = append(words, fs.Arg(0))
		args = fs.Args()[1:]
	}
	sub := "run"
	if len(words) > 0 {
		sub, words = words[0], words[1:]
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if *appPath == "" {
		*appPath = filepath.Join(filepath.Dir(self), "covey")
	}
	switch sub {
	case "run":
		if err := trayAllowed(state); err != nil {
			return err
		}
		return runTray(state, self, *appPath)
	case "status":
		return output(trayStatus())
	case "quit":
		if err := quitTray(); err != nil {
			return err
		}
		return output(map[string]any{"running": false})
	case "autostart":
		if len(words) != 1 {
			return errors.New("tray autostart on|off|status [--app PATH]")
		}
		switch words[0] {
		case "on":
			if err := trayAllowed(state); err != nil {
				return err
			}
			if err := writeTrayAutostart(self, state, *appPath); err != nil {
				return err
			}
		case "off":
			if err := removeTrayAutostart(); err != nil {
				return err
			}
		case "status":
		default:
			return errors.New("tray autostart on|off|status")
		}
		return output(trayStatus())
	}
	return errors.New("tray [run|status|quit|autostart on|off|status] [--app PATH]")
}

// trayEnabled reports whether the owner added the tray icon (the "tray" add-on).
func trayEnabled(state string) (bool, error) {
	s, err := storage.Open(state)
	if err != nil {
		return false, err
	}
	defer s.Close()
	return s.ModuleEnabled("tray"), nil
}

func trayAllowed(state string) error {
	on, err := trayEnabled(state)
	if err == nil && !on {
		err = errors.New("turn on Tray icon in Settings → Add-ons first")
	}
	return err
}

func removeTrayAutostart() error {
	if err := os.Remove(trayAutostartPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func quitTray() error {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return err
	}
	defer conn.Close()
	if !nameOwned(conn, trayBusName) {
		return nil
	}
	return conn.Object(trayBusName, trayBusPath).Call(trayBusName+".Quit", 0).Err
}

// followTray applies the add-on's switch: on shows the icon now and at login, off leaves neither
// a process nor a login entry. A device without the desktop app gets no icon.
func followTray(state string, on bool) error {
	if !on {
		err := removeTrayAutostart()
		if quitErr := quitTray(); err == nil && os.Getenv("DBUS_SESSION_BUS_ADDRESS") != "" {
			err = quitErr
		}
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	for _, app := range []string{filepath.Join(filepath.Dir(self), "covey"), filepath.Join(state, "app", "covey")} {
		if st, err := os.Stat(app); err != nil || !st.Mode().IsRegular() || st.Mode()&0o111 == 0 {
			continue
		}
		if err := writeTrayAutostart(self, state, app); err != nil {
			return err
		}
		cmd := exec.Command(self, "--state", state, "tray", "--app", app)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		return cmd.Start()
	}
	return nil
}

func nameOwned(conn *dbus.Conn, name string) bool {
	var owned bool
	return conn.BusObject().Call("org.freedesktop.DBus.NameHasOwner", 0, name).Store(&owned) == nil && owned
}

// trayStatus tells the app whether an indicator host is present, whether the
// tray runs and whether it starts at login.
func trayStatus() map[string]any {
	desktop := os.Getenv("XDG_CURRENT_DESKTOP")
	out := map[string]any{"desktop": desktop, "autostart": trayAutostartEnabled()}
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		out["error"] = "no session bus: " + err.Error()
		return out
	}
	defer conn.Close()
	host := linuxtray.Watcher(conn)
	out["host"] = host
	out["running"] = nameOwned(conn, trayBusName)
	if !host && strings.Contains(strings.ToUpper(desktop), "GNOME") {
		out["hint"] = "GNOME shows tray icons only with the AppIndicator and KStatusNotifierItem Support extension (package gnome-shell-extension-appindicator). Install and enable it, then log out and back in."
	} else if !host {
		out["hint"] = "This desktop has no tray (StatusNotifierItem) host running."
	}
	return out
}

func trayAutostartPath() string {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "autostart", trayAutorun)
}

func trayAutostartEnabled() bool {
	data, err := os.ReadFile(trayAutostartPath())
	return err == nil && !bytes.Contains(data, []byte("\nHidden=true"))
}

// desktopQuote quotes an Exec argument per the Desktop Entry specification.
func desktopQuote(s string) string {
	r := strings.NewReplacer(`\`, `\\\\`, `"`, `\"`, "`", "\\`", "$", `\$`, "%", "%%")
	return `"` + r.Replace(s) + `"`
}

func writeTrayAutostart(self, state, app string) error {
	path := trayAutostartPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	entry := strings.Join([]string{
		"[Desktop Entry]",
		"Type=Application",
		"Name=Covey tray",
		"Comment=Quick actions for your Covey devices",
		"Exec=" + strings.Join([]string{desktopQuote(self), "--state", desktopQuote(state), "tray", "--app", desktopQuote(app)}, " "),
		"Icon=covey",
		"Terminal=false",
		"NoDisplay=true",
		"X-GNOME-Autostart-enabled=true",
		"X-KDE-autostart-after=panel",
		"",
	}, "\n")
	tmp, err := os.CreateTemp(filepath.Dir(path), ".covey-tray-")
	if err != nil {
		return err
	}
	_, err = tmp.WriteString(entry)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}

type trayControl struct{ app *trayApp }

func (c trayControl) Quit() *dbus.Error {
	c.app.stop()
	return nil
}

func (c trayControl) Refresh() *dbus.Error {
	go c.app.refresh()
	return nil
}

// OpenPage shows a Covey page (a clicked chat alert's chat), starting Covey when it is closed.
func (c trayControl) OpenPage(page string) *dbus.Error {
	go c.app.openApp(page)
	return nil
}

func runTray(state, self, app string) error {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return fmt.Errorf("the tray needs a desktop session bus: %w", err)
	}
	defer conn.Close()
	reply, err := conn.RequestName(trayBusName, dbus.NameFlagDoNotQueue)
	if err != nil {
		return err
	}
	if reply != dbus.RequestNameReplyPrimaryOwner {
		return output(map[string]any{"running": true, "message": "the Covey tray is already running"})
	}
	t := &trayApp{state: state, self: self, app: app, conn: conn, quit: make(chan struct{})}
	if err := conn.Export(trayControl{t}, trayBusPath, trayBusName); err != nil {
		return err
	}
	t.tray, err = linuxtray.New(conn, "covey", "Covey")
	if err != nil {
		return err
	}
	defer t.tray.Close()
	// A click opens the newest chat waiting for the owner (and acknowledges its tray badge), else Covey.
	t.tray.OnActivate = func() {
		if w := attentionList(t.state); len(w) > 0 && w[0].Page != "" {
			_ = attentionRemove(t.state, w[0].Key)
			go t.refresh()
			t.openApp(w[0].Page)
			return
		}
		t.openApp("")
	}
	t.tray.OnMenuOpen = t.refresh
	t.refresh()
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		select {
		case <-sigs:
			t.stop()
		case <-t.quit:
		}
	}()
	// The agent writes the waiting chats; a changed file refreshes the tray within 2 s.
	go func() {
		var seen time.Time
		tick := time.NewTicker(2 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-t.quit:
				return
			case <-tick.C:
				st, err := os.Stat(attentionPath(t.state))
				mod := time.Time{}
				if err == nil {
					mod = st.ModTime()
				}
				if !mod.Equal(seen) {
					seen = mod
					t.refresh()
				}
			}
		}
	}()
	go func() {
		tick := time.NewTicker(20 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-t.quit:
				return
			case <-tick.C:
				t.refresh()
			}
		}
	}()
	return t.tray.Run(t.quit)
}

func (t *trayApp) stop() { t.quitOnce.Do(func() { close(t.quit) }) }

// cli runs this covey-core with the shared state directory.
func (t *trayApp) cli(ctx context.Context, input []byte, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, t.self, append([]string{"--state", t.state}, args...)...)
	if input != nil {
		cmd.Stdin = bytes.NewReader(input)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		var msg struct {
			Message string `json:"message"`
		}
		for _, raw := range [][]byte{out, stderr.Bytes()} {
			if json.Unmarshal(bytes.TrimSpace(raw), &msg) == nil && msg.Message != "" {
				return out, errors.New(msg.Message)
			}
		}
		if s := strings.TrimSpace(stderr.String()); s != "" {
			return out, errors.New(s)
		}
	}
	return out, err
}

func (t *trayApp) load() trayModel {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var m trayModel
	if raw, err := t.cli(ctx, nil, "peers"); err == nil {
		var peers []trayPeer
		_ = json.Unmarshal(raw, &peers)
		for _, p := range peers {
			p.Name = protocol.DeviceDisplayName(p.Name)
			switch p.Status {
			case "paired":
				m.peers = append(m.peers, p)
			case "pending":
				m.pending = append(m.pending, p)
			}
		}
	}
	if raw, err := t.cli(ctx, nil, "share-inbox"); err == nil {
		_ = json.Unmarshal(raw, &m.texts)
		slices.SortFunc(m.texts, func(a, b trayText) int { return int(b.Received - a.Received) })
	}
	m.agent = agentState(ctx)
	m.login = trayAutostartEnabled()
	m.waiting = attentionList(t.state)
	return m
}

func agentState(ctx context.Context) string {
	out, _ := exec.CommandContext(ctx, "systemctl", "--user", "show", "-p", "LoadState,ActiveState", "--value", agentUnit).Output()
	lines := strings.Fields(string(out))
	if len(lines) < 2 || lines[0] == "not-found" {
		return "none"
	}
	return lines[1]
}

func (t *trayApp) refresh() {
	t.mu.Lock()
	if t.refreshing {
		t.mu.Unlock()
		return
	}
	t.refreshing = true
	t.mu.Unlock()
	m := t.load()
	key, _ := json.Marshal([]any{m.peers, m.pending, m.agent, len(m.texts), m.login, firstText(m.texts), m.waiting})
	t.mu.Lock()
	t.refreshing = false
	changed := string(key) != t.last
	t.last = string(key)
	t.mu.Unlock()
	if !changed {
		return
	}
	// A chat that newly needs the owner blinks the icon for 20 s; it keeps its badge until
	// every waiting chat was answered.
	keys := map[string]bool{}
	fresh := false
	for _, w := range m.waiting {
		keys[w.Key] = true
		fresh = fresh || !t.waitingKeys[w.Key]
	}
	t.waitingKeys = keys
	switch {
	case len(m.waiting) > 0 && fresh:
		t.tray.SetAttention(true, 20*time.Second)
	case len(m.waiting) > 0 || len(m.pending) > 0:
		t.tray.SetAttention(true, 0)
	default:
		t.tray.SetAttention(false, 0)
	}
	t.tray.SetToolTip("Covey", trayTooltip(m))
	t.tray.SetMenu(t.menu(m))
}

func firstText(texts []trayText) string {
	if len(texts) == 0 {
		return ""
	}
	return texts[0].ID
}

func trayTooltip(m trayModel) string {
	parts := []string{fmt.Sprintf("%d paired device(s)", len(m.peers))}
	if len(m.waiting) > 0 {
		parts = append([]string{fmt.Sprintf("%d chat(s) need you", len(m.waiting))}, parts...)
	}
	if len(m.pending) > 0 {
		parts = append(parts, fmt.Sprintf("%d pairing request(s)", len(m.pending)))
	}
	parts = append(parts, "agent "+agentLabel(m.agent))
	return strings.Join(parts, " · ")
}

func agentLabel(state string) string {
	switch state {
	case "active":
		return "running"
	case "none":
		return "not installed"
	case "activating", "reloading":
		return "starting"
	case "failed":
		return "failed"
	}
	return "stopped"
}

func (t *trayApp) menu(m trayModel) []*linuxtray.Item {
	items := []*linuxtray.Item{
		{Label: "Covey · agent " + agentLabel(m.agent)},
		{Label: "Open Covey", Icon: "window-new", OnClick: func() { t.openApp("") }},
		linuxtray.Separator(),
	}
	for i, w := range m.waiting {
		if i == 8 {
			items = append(items, &linuxtray.Item{Label: fmt.Sprintf("%d more chats need you…", len(m.waiting)-i),
				Icon: "dialog-information", OnClick: func() { t.openApp("projects") }})
			break
		}
		entry := w
		items = append(items, &linuxtray.Item{Label: "Needs you: " + clipLabel(entry.Title, 60), Icon: "dialog-information",
			OnClick: func() {
				_ = attentionRemove(t.state, entry.Key)
				go t.refresh()
				t.openApp(entry.Page)
			}})
	}
	if len(m.waiting) > 0 {
		items = append(items, linuxtray.Separator())
	}
	for _, p := range m.pending {
		items = append(items, &linuxtray.Item{
			Label:   "Pairing request: " + p.Name + "…",
			Icon:    "dialog-warning",
			OnClick: func() { t.openApp("devices") },
		})
	}
	if len(m.peers) == 0 {
		items = append(items, &linuxtray.Item{Label: "Pair a device…", Icon: "list-add", OnClick: func() { t.openApp("devices") }})
	}
	for _, p := range m.peers {
		items = append(items, &linuxtray.Item{Label: p.Name, Icon: "computer", Children: []*linuxtray.Item{
			{Label: "Send files…", Icon: "document-send", OnClick: func() { t.sendFiles(p) }},
			{Label: "Send clipboard", Icon: "edit-paste", OnClick: func() { t.sendClipboard(p) }},
			linuxtray.Separator(),
			{Label: "Browse files", Icon: "folder", OnClick: func() { t.openApp("files:" + p.ID) }},
			{Label: "Remote desktop", Icon: "preferences-desktop-remote-desktop", OnClick: func() { t.openApp("desktop:" + p.ID) }},
			{Label: "Terminal", Icon: "utilities-terminal", OnClick: func() { t.openApp("terminal:" + p.ID) }},
			{Label: "Device details", Icon: "dialog-information", OnClick: func() { t.openApp("device:" + p.ID) }},
		}})
	}
	items = append(items, linuxtray.Separator(),
		&linuxtray.Item{Label: "Quick share…", Icon: "send-to", OnClick: func() { t.openApp("share") }})
	received := []*linuxtray.Item{
		{Label: "Open received files", Icon: "folder-download", OnClick: t.openReceived},
	}
	for _, text := range m.texts[:min(len(m.texts), 5)] {
		received = append(received, &linuxtray.Item{
			Label:   "Copy “" + preview(text.Text, 40) + "” from " + protocol.DeviceDisplayName(text.PeerName),
			Icon:    "edit-copy",
			OnClick: func() { t.copyText(text.Text) },
		})
	}
	items = append(items, &linuxtray.Item{Label: "Received", Icon: "mail-inbox", Children: received})
	agent := []*linuxtray.Item{}
	switch m.agent {
	case "none":
		agent = append(agent, &linuxtray.Item{Label: "No agent service is installed"})
	case "active", "activating", "reloading":
		agent = append(agent,
			&linuxtray.Item{Label: "Restart agent", Icon: "view-refresh", OnClick: func() { t.agent("restart") }},
			&linuxtray.Item{Label: "Stop agent (devices cannot reach this computer)", Icon: "media-playback-stop", OnClick: func() { t.agent("stop") }})
	default:
		agent = append(agent, &linuxtray.Item{Label: "Start agent", Icon: "media-playback-start", OnClick: func() { t.agent("start") }})
	}
	items = append(items,
		&linuxtray.Item{Label: "Agent", Icon: "network-server", Children: agent},
		&linuxtray.Item{Label: "Settings", Icon: "preferences-system", OnClick: func() { t.openApp("settings") }},
		linuxtray.Separator(),
		&linuxtray.Item{Label: "Show this icon at login", Check: true, Checked: m.login, OnClick: func() { t.toggleLogin(!m.login) }},
		&linuxtray.Item{Label: "Hide tray icon", Icon: "application-exit", OnClick: t.stop},
	)
	return items
}

func preview(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n-1]) + "…"
}

// openApp raises the running app (or starts it) and asks it to show page:
// "", devices, share, settings, device:ID, files:ID, desktop:ID, terminal:ID.
func (t *trayApp) openApp(page string) {
	if nameOwned(t.conn, appBusName) {
		obj := t.conn.Object(appBusName, appBusPath)
		var err error
		if page == "" {
			err = obj.Call("org.freedesktop.Application.Activate", 0, map[string]dbus.Variant{}).Err
		} else {
			err = obj.Call("org.freedesktop.Application.ActivateAction", 0, "open-page",
				[]dbus.Variant{dbus.MakeVariant(page)}, map[string]dbus.Variant{}).Err
		}
		if err == nil {
			return
		}
	}
	args := []string{}
	if page != "" {
		args = append(args, "--page="+page)
	}
	cmd := exec.Command(t.app, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.notify("Covey could not start", err.Error())
		return
	}
	go func() { _ = cmd.Wait() }()
}

func (t *trayApp) openReceived() {
	dir := filepath.Join(t.state, "shared-files")
	_ = os.MkdirAll(dir, 0o700)
	if err := exec.Command("xdg-open", dir).Start(); err != nil {
		t.notify("Covey", "Could not open "+dir)
	}
}

func (t *trayApp) agent(action string) {
	if err := exec.Command("systemctl", "--user", action, agentUnit).Run(); err != nil {
		t.notify("Covey agent", "Could not "+action+" the agent: "+err.Error())
	}
	t.refresh()
}

func (t *trayApp) toggleLogin(on bool) {
	var err error
	if on {
		err = writeTrayAutostart(t.self, t.state, t.app)
	} else {
		err = removeTrayAutostart()
	}
	if err != nil {
		t.notify("Covey", err.Error())
	}
	t.refresh()
}

func (t *trayApp) copyText(text string) {
	for _, c := range [][]string{{"wl-copy"}, {"xclip", "-selection", "clipboard"}, {"xsel", "-bi"}} {
		if _, err := exec.LookPath(c[0]); err != nil {
			continue
		}
		cmd := exec.Command(c[0], c[1:]...)
		cmd.Stdin = strings.NewReader(text)
		if cmd.Run() == nil {
			return
		}
	}
	t.notify("Covey", "Install wl-clipboard (Wayland) or xclip (X11) to copy text.")
}

func readClipboard() (string, error) {
	for _, c := range [][]string{{"wl-paste", "--no-newline", "--type", "text/plain"}, {"xclip", "-o", "-selection", "clipboard"}, {"xsel", "-bo"}} {
		if _, err := exec.LookPath(c[0]); err != nil {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		out, err := exec.CommandContext(ctx, c[0], c[1:]...).Output()
		cancel()
		if err == nil {
			return string(out), nil
		}
	}
	return "", errors.New("install wl-clipboard (Wayland) or xclip (X11) to read the clipboard")
}

func (t *trayApp) sendClipboard(p trayPeer) {
	text, err := readClipboard()
	if err != nil {
		t.notify("Covey", err.Error())
		return
	}
	if strings.TrimSpace(text) == "" {
		t.notify("Covey", "The clipboard has no text.")
		return
	}
	if len(text) > protocol.MaxSharedTextBytes {
		t.notify("Covey", fmt.Sprintf("The clipboard text is longer than %d bytes; send it as a file instead.", protocol.MaxSharedTextBytes))
		return
	}
	id := make([]byte, 16)
	_, _ = rand.Read(id)
	body, _ := json.Marshal(protocol.TextShareRequest{ID: hex.EncodeToString(id), Text: text})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	args, err := t.routeArgs(ctx, p.ID)
	if err == nil {
		_, err = t.cli(ctx, body, append(args, "send-text", p.ID, "-")...)
	}
	if err != nil {
		t.notify("Clipboard not sent to "+p.Name, err.Error())
		return
	}
	t.notify("Clipboard sent", "Delivered to "+p.Name+".")
}

func (t *trayApp) sendFiles(p trayPeer) {
	paths, err := pickFiles(t.conn, "Send to "+p.Name)
	if err != nil {
		t.notify("Covey", err.Error())
		return
	}
	if len(paths) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	args, err := t.routeArgs(ctx, p.ID)
	if err != nil {
		t.notify("Files not sent to "+p.Name, err.Error())
		return
	}
	var sent, failed []string
	var lastErr error
	for _, path := range paths {
		op := "send-file"
		if info, err := os.Stat(path); err == nil && info.IsDir() {
			op = "send-folder"
		}
		if _, err := t.cli(ctx, nil, append(slices.Clone(args), op, p.ID, path)...); err != nil {
			failed = append(failed, filepath.Base(path))
			lastErr = err
		} else {
			sent = append(sent, filepath.Base(path))
		}
	}
	if len(failed) > 0 {
		t.notify(fmt.Sprintf("%d of %d not sent to %s", len(failed), len(paths), p.Name), strings.Join(failed, ", ")+": "+lastErr.Error())
		return
	}
	t.notify("Sent to "+p.Name, strings.Join(sent, ", "))
}

// routeArgs repeats the app's routing for a device operation: the approved
// LAN, then the transport saved for the device (see LocalCore.cliArguments).
func (t *trayApp) routeArgs(ctx context.Context, peer string) ([]string, error) {
	var args []string
	network := map[string]any{}
	if data, err := os.ReadFile(filepath.Join(t.state, "network.json")); err == nil {
		_ = json.Unmarshal(data, &network)
	}
	if network["interface"] == nil {
		if iface := defaultRouteInterface(); iface != "" {
			if raw, err := t.cli(ctx, nil, "networks"); err == nil {
				var nets []map[string]any
				_ = json.Unmarshal(raw, &nets)
				for _, n := range nets {
					if n["interface"] == iface {
						network = n
						break
					}
				}
			}
		}
	}
	switch network["kind"] {
	case "hotspot", "wifi_direct", "wifi_join":
		args = append(args, "--manual-lan-context")
	}
	if iface, ok := network["interface"].(string); ok && iface != "" {
		if cidr, ok := network["cidr"].(string); ok && cidr != "" {
			args = append(args, "--interface", iface, "--lan-cidr", cidr)
		}
	}
	raw, err := t.cli(ctx, nil, "connection", peer)
	if err != nil {
		return nil, err
	}
	var c map[string]any
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, err
	}
	str := func(k string) string { s, _ := c[k].(string); return s }
	endpoint := func(alt string) string {
		if e := str("endpoint"); e != "" {
			return e
		}
		return str(alt)
	}
	switch transport := str("transport"); transport {
	case "tailnet":
		args = append(args, "--transport", "tailnet")
		if ep := endpoint("tailnet_endpoint"); ep != "" {
			args = append(args, "--endpoint", ep)
		}
	case "wireguard":
		args = append(args, "--wireguard-tunnel-only", "--transport", "wireguard")
		if ep := endpoint("wireguard_endpoint"); ep != "" {
			args = append(args, "--endpoint", ep)
		}
	case "adb", "ssh":
		args = append(args, "--transport", transport)
		if ep := endpoint(transport + "_endpoint"); ep != "" {
			args = append(args, "--endpoint", ep)
		}
	default:
		if link := str("active_link"); (link == "hotspot" || link == "wifi_direct") && str("endpoint") != "" {
			args = append(args, "--endpoint", str("endpoint"))
		}
	}
	return args, nil
}

// defaultRouteInterface names the interface of the IPv4 default route.
func defaultRouteInterface() string {
	f, err := os.Open("/proc/net/route")
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) > 2 && fields[1] == "00000000" && fields[0] != "Iface" {
			return fields[0]
		}
	}
	return ""
}

// pickFiles asks the desktop's file chooser (xdg-desktop-portal) for files.
func pickFiles(conn *dbus.Conn, title string) ([]string, error) {
	token := make([]byte, 8)
	_, _ = rand.Read(token)
	handle := "covey" + hex.EncodeToString(token)
	sender := strings.ReplaceAll(strings.TrimPrefix(conn.Names()[0], ":"), ".", "_")
	expected := dbus.ObjectPath("/org/freedesktop/portal/desktop/request/" + sender + "/" + handle)
	if err := conn.AddMatchSignal(dbus.WithMatchObjectPath(expected), dbus.WithMatchInterface("org.freedesktop.portal.Request"), dbus.WithMatchMember("Response")); err != nil {
		return nil, err
	}
	defer conn.RemoveMatchSignal(dbus.WithMatchObjectPath(expected), dbus.WithMatchInterface("org.freedesktop.portal.Request"), dbus.WithMatchMember("Response"))
	signals := make(chan *dbus.Signal, 4)
	conn.Signal(signals)
	defer conn.RemoveSignal(signals)
	var path dbus.ObjectPath
	err := conn.Object("org.freedesktop.portal.Desktop", "/org/freedesktop/portal/desktop").Call(
		"org.freedesktop.portal.FileChooser.OpenFile", 0, "", title, map[string]dbus.Variant{
			"handle_token": dbus.MakeVariant(handle),
			"multiple":     dbus.MakeVariant(true),
			"modal":        dbus.MakeVariant(true),
			"accept_label": dbus.MakeVariant("Send"),
		}).Store(&path)
	if err != nil {
		return nil, fmt.Errorf("the desktop file chooser (xdg-desktop-portal) is unavailable: %w", err)
	}
	timeout := time.After(30 * time.Minute)
	for {
		select {
		case <-timeout:
			return nil, nil
		case sig := <-signals:
			if sig.Path != path || sig.Name != "org.freedesktop.portal.Request.Response" || len(sig.Body) != 2 {
				continue
			}
			if code, _ := sig.Body[0].(uint32); code != 0 {
				return nil, nil
			}
			results, _ := sig.Body[1].(map[string]dbus.Variant)
			uris, _ := results["uris"].Value().([]string)
			var paths []string
			for _, raw := range uris {
				u, err := url.Parse(raw)
				if err == nil && u.Scheme == "file" {
					paths = append(paths, u.Path)
				}
			}
			return paths, nil
		}
	}
}

func (t *trayApp) notify(summary, body string) {
	_ = t.conn.Object("org.freedesktop.Notifications", "/org/freedesktop/Notifications").Call(
		"org.freedesktop.Notifications.Notify", 0, "Covey", uint32(0), "covey", summary, body,
		[]string{}, map[string]dbus.Variant{}, int32(6000)).Err
}

// clipLabel shortens a menu label to n runes.
func clipLabel(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}
