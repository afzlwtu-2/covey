//go:build !slim || agents || mcp

// `covey secret`: agents read and write the Agent Hub's encrypted credentials through the Covey agent (never by path), asking for the owner's PIN in their chat when needed, across paired devices, with use leases for rotating tokens and RAM-only file leases.
package main

import (
	"bytes"
	"context"
	gwsocket "covey/internal/netgw/socket"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"golang.org/x/term"

	"covey/internal/agentchat"
	"covey/internal/hubstore"
)

const secretUsage = `secret list                        names, kinds and logins (no PIN needed)
secret get NAME                    print the value
secret env NAME -- COMMAND...      run COMMAND with the entry's KEY=VALUE lines in its environment
secret file NAME [--minutes M]     put the value in a private RAM file (10 min) and print its path
secret ssh NAME [-- SSH-ARGS...]   connect with a stored SSH login (password or private key)
secret lease NAME [--minutes M]    take a rotating token's use lease (30 min) and print the value
secret put NAME [--kind K] [--rotating] [--host H] [--user U] [--port P] [--url U] [--note N] < VALUE
secret release NAME                end this device's use lease
secret import [--remove]           encrypt ~/.config/agent-secrets into the store; --remove then
                                   deletes each plain file whose stored value reads back identical
                                   (store unlocked; symlinked project folders and backups stay)
secret status
secret shell [--minutes M] [-- COMMAND...]
                                   you type the PIN here, then COMMAND (default your shell, e.g.
                                   claude or codex) reads credentials without asking until it
                                   exits or M minutes pass (default 12 h)
secret lock                        lock this chat or terminal (outside both: the whole device)
Options: --device NAME reads from a paired device; --wait SECONDS (default 120) waits for the
owner's PIN in this chat (COVEY_CHAT_ID). Kinds: ssh token password key env keystore url file note.`

// secretClient calls the agent's chat API (and, through it, paired devices).
type secretClient struct {
	state  string
	chat   string
	device string // a paired device's ID
	wait   int
	hc     *http.Client
}

type apiError struct {
	Code, Message string
	Status        int
}

func (e *apiError) Error() string {
	return firstNonEmptyString(e.Message, e.Code, strconv.Itoa(e.Status))
}

// newChatClient talks to this device's Covey agent over STATE/chat.sock, waiting up to wait
// seconds for the owner's PIN. A Covey chat names itself (COVEY_CHAT_ID); a terminal started
// with covey secret shell or covey agents carries its grant (COVEY_SECRET_GRANT).
func newChatClient(state string, wait int) *secretClient {
	c := &secretClient{state: state, chat: firstNonEmptyString(os.Getenv("COVEY_CHAT_ID"), os.Getenv("COVEY_SECRET_GRANT")), wait: wait}
	c.hc = &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d gwsocket.Dialer
		return d.DialContext(ctx, "unix", chatSocket(state))
	}}, Timeout: time.Duration(wait)*time.Second + 90*time.Second}
	return c
}

func (c *secretClient) call(device, method, path string, in, out any) error {
	return c.callCtx(context.Background(), device, method, path, in, out)
}

// callCtx is call that gives up when ctx ends (a long poll the screen no longer needs).
func (c *secretClient) callCtx(ctx context.Context, device, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	if device != "" {
		path = "/peer/" + device + path
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://covey"+path, body)
	if err != nil {
		return err
	}
	res, err := c.hc.Do(req)
	if err != nil {
		return fmt.Errorf("the Covey agent is not running (%w)", err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if res.StatusCode >= 300 {
		var e apiError
		_ = json.Unmarshal(raw, &e)
		e.Status = res.StatusCode
		return &e
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}

func isCode(err error, code string) bool {
	var e *apiError
	return errors.As(err, &e) && e.Code == code
}

// resolveDevice finds a paired device by name or ID.
func (c *secretClient) resolveDevice(name string) (string, error) {
	var out struct {
		Devices []agentchat.HubDevice `json:"devices"`
	}
	if err := c.call("", http.MethodGet, agentchat.Prefix+"/hub/devices", nil, &out); err != nil {
		return "", err
	}
	for _, d := range out.Devices {
		if d.ID == name || strings.EqualFold(d.Name, name) {
			return d.ID, nil
		}
	}
	for _, d := range out.Devices {
		if strings.HasPrefix(d.ID, name) {
			return d.ID, nil
		}
	}
	return "", fmt.Errorf("no paired device %q", name)
}

// remote retries a paired device's read once the owner has sent its PIN for this chat.
func (c *secretClient) remote(name string, try func() error) error {
	err := try()
	if c.device == "" || !isCode(err, "hub_locked") || c.chat == "" || c.wait <= 0 || strings.HasPrefix(c.chat, hubstore.TerminalPrefix) {
		return explainLocked(err, c.chat)
	}
	fmt.Fprintf(os.Stderr, "covey secret: waiting up to %ds for the owner's PIN in Covey…\n", c.wait)
	if werr := c.call("", http.MethodPost, agentchat.Prefix+"/sessions/"+c.chat+"/secret-wait",
		map[string]any{"name": name, "device": c.device, "wait": c.wait}, nil); werr != nil {
		return explainLocked(werr, c.chat)
	}
	return explainLocked(try(), c.chat)
}

func explainLocked(err error, chat string) error {
	if isCode(err, "hub_locked") && strings.HasPrefix(chat, hubstore.TerminalPrefix) {
		return errors.New(err.Error() + ": this terminal's unlock has ended; start the agent again with covey secret shell -- AGENT")
	}
	if isCode(err, "hub_locked") && chat == "" {
		return errors.New(err.Error() + ": the owner can start this agent with covey secret shell -- AGENT (typing the PIN there), unlock the device in Covey (Agents → Hub → Credentials), or run it in a Covey chat, which asks for the PIN")
	}
	return err
}

func (c *secretClient) read(name string) (agentchat.SecretValue, error) {
	var v agentchat.SecretValue
	q := url.Values{"name": {name}}
	if c.chat != "" {
		q.Set("chat", c.chat)
	}
	if c.device == "" && c.chat != "" && c.wait > 0 && !strings.HasPrefix(c.chat, hubstore.TerminalPrefix) {
		// Check without blocking first so we can tell stderr immediately when waiting for the PIN.
		err := c.call("", http.MethodGet, agentchat.Prefix+"/hub/secrets/item?"+q.Encode(), nil, &v)
		if err == nil || !isCode(err, "hub_locked") {
			return v, explainLocked(err, c.chat)
		}
		fmt.Fprintf(os.Stderr, "covey secret: Hub locked, asking the owner for the PIN in Covey, waiting up to %ds…\n", c.wait)
		q.Set("wait", strconv.Itoa(c.wait))
		err = c.call("", http.MethodGet, agentchat.Prefix+"/hub/secrets/item?"+q.Encode(), nil, &v)
		return v, explainLocked(err, c.chat)
	}
	if c.device == "" && c.chat != "" && c.wait > 0 {
		q.Set("wait", strconv.Itoa(c.wait))
	}
	err := c.remote(name, func() error {
		return c.call(c.device, http.MethodGet, agentchat.Prefix+"/hub/secrets/item?"+q.Encode(), nil, &v)
	})
	return v, err
}

// filesRoot is where this device keeps RAM-only file leases (the agent removes them when they
// expire, after a crash too).
func (c *secretClient) filesRoot() (string, error) {
	var out struct {
		Files string `json:"files"`
	}
	if err := c.call("", http.MethodGet, agentchat.Prefix+"/hub/store", nil, &out); err != nil {
		return "", err
	}
	if out.Files == "" {
		return "", errors.New("the Covey agent did not name a place for credential files")
	}
	return out.Files, nil
}

func secretCommand(state string, args []string, stdin io.Reader) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		fmt.Println(secretUsage)
		return nil
	}
	op, args := args[0], args[1:]
	flags := map[string]string{}
	bools := map[string]bool{}
	var pos, rest []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			rest = args[i+1:]
			i = len(args)
		case a == "--rotating", a == "--remove":
			bools[a[2:]] = true
		case strings.HasPrefix(a, "--"):
			k, v, ok := strings.Cut(a[2:], "=")
			if !ok {
				if i+1 >= len(args) {
					return fmt.Errorf("%s needs a value\n%s", a, secretUsage)
				}
				i++
				v = args[i]
			}
			flags[k] = v
		default:
			pos = append(pos, a)
		}
	}
	// A Covey chat names itself; a terminal started with covey secret shell carries its grant.
	wait := 120
	if w, ok := flags["wait"]; ok {
		n, err := strconv.Atoi(w)
		if err != nil || n < 0 {
			return errors.New("--wait takes seconds")
		}
		wait = n
	}
	c := newChatClient(state, wait)
	if d := flags["device"]; d != "" {
		id, err := c.resolveDevice(d)
		if err != nil {
			return err
		}
		c.device = id
	}
	minutes := 0
	if m, ok := flags["minutes"]; ok {
		n, err := strconv.Atoi(m)
		if err != nil || n <= 0 {
			return errors.New("--minutes takes a whole number of minutes")
		}
		minutes = n
	}
	name := ""
	needName := op != "list" && op != "status" && op != "shell" && op != "lock" && op != "import"
	if needName {
		if len(pos) != 1 {
			return fmt.Errorf("covey secret %s needs one NAME\n%s", op, secretUsage)
		}
		name = pos[0]
	}
	switch op {
	case "status":
		var out map[string]any
		if err := c.call(c.device, http.MethodGet, agentchat.Prefix+"/hub/store?chat="+url.QueryEscape(c.chat), nil, &out); err != nil {
			return err
		}
		b, _ := json.MarshalIndent(out, "", "  ")
		fmt.Println(string(b))
		return nil
	case "import":
		var out hubstore.ImportResult
		if err := c.call("", http.MethodPost, agentchat.Prefix+"/hub/secrets/import", map[string]bool{"remove": bools["remove"]}, &out); err != nil {
			return err
		}
		fmt.Printf("imported %d, skipped %d", len(out.Added), len(out.Skipped))
		if bools["remove"] {
			fmt.Printf(", plain copies deleted %d, kept %d", len(out.Removed), len(out.Kept))
		}
		fmt.Println()
		for _, k := range out.Kept {
			fmt.Println("kept:", k)
		}
		for _, k := range out.Skipped {
			fmt.Println("skipped:", k)
		}
		return nil
	case "list":
		var out struct {
			Entries []hubstore.Entry `json:"entries"`
			Leases  []hubstore.Lease `json:"leases"`
		}
		if err := c.call(c.device, http.MethodGet, agentchat.Prefix+"/hub/secrets", nil, &out); err != nil {
			return err
		}
		held := map[string]hubstore.Lease{}
		for _, l := range out.Leases {
			held[l.Name] = l
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "NAME\tKIND\tLOGIN / URL\tNOTE")
		for _, e := range out.Entries {
			login := e.URL
			if e.Host != "" {
				login = e.Host
				if e.User != "" {
					login = e.User + "@" + login
				}
				if e.Port != "" {
					login += ":" + e.Port
				}
			}
			note := e.Note
			if e.Rotating {
				note = strings.TrimSpace("rotating " + note)
				if l, ok := held[e.Name]; ok {
					note += " (in use on " + firstNonEmptyString(l.HolderName, l.Holder) + ")"
				}
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", e.Name, e.Kind, login, note)
		}
		return tw.Flush()
	case "get":
		v, err := c.read(name)
		if err != nil {
			return err
		}
		_, err = os.Stdout.Write(v.Value)
		return err
	case "lease":
		var v agentchat.SecretValue
		var err error
		if c.device == "" && c.chat != "" && c.wait > 0 && !strings.HasPrefix(c.chat, hubstore.TerminalPrefix) {
			err = c.call("", http.MethodPost, agentchat.Prefix+"/hub/secrets/lease",
				agentchat.SecretRead{Name: name, Chat: c.chat, Minutes: minutes}, &v)
			if isCode(err, "hub_locked") {
				fmt.Fprintf(os.Stderr, "covey secret: Hub locked, asking the owner for the PIN in Covey, waiting up to %ds…\n", c.wait)
				err = c.call("", http.MethodPost, agentchat.Prefix+"/hub/secrets/lease",
					agentchat.SecretRead{Name: name, Chat: c.chat, Minutes: minutes, Wait: c.wait}, &v)
			}
			err = explainLocked(err, c.chat)
		} else {
			err = c.remote(name, func() error {
				return c.call(c.device, http.MethodPost, agentchat.Prefix+"/hub/secrets/lease",
					agentchat.SecretRead{Name: name, Chat: c.chat, Minutes: minutes, Wait: map[bool]int{true: c.wait}[c.device == ""]}, &v)
			})
		}
		if err != nil {
			return err
		}
		if v.Lease != nil {
			fmt.Fprintf(os.Stderr, "covey secret: leased until %s; write a refreshed token back with `covey secret put %s`, then `covey secret release %s`\n",
				time.UnixMilli(v.Lease.Until).UTC().Format("15:04Z"), name, name)
		}
		_, err = os.Stdout.Write(v.Value)
		return err
	case "release":
		return c.call(c.device, http.MethodDelete, agentchat.Prefix+"/hub/secrets/lease?name="+url.QueryEscape(name), nil, nil)
	case "put":
		value, err := io.ReadAll(io.LimitReader(stdin, hubstore.MaxValue+1))
		if err != nil {
			return err
		}
		if len(value) > hubstore.MaxValue {
			return hubstore.ErrTooBig
		}
		e := hubstore.Entry{Name: name, Kind: flags["kind"], Host: flags["host"], User: flags["user"], Port: flags["port"], URL: flags["url"], Note: flags["note"], Rotating: bools["rotating"]}
		if e.Kind == "" {
			g := hubstore.Guess(name)
			e.Kind = g.Kind
			if e.Kind == hubstore.KindFile {
				e.Kind = hubstore.KindToken
			}
		}
		var out hubstore.Entry
		if err := c.call(c.device, http.MethodPost, agentchat.Prefix+"/hub/secrets/item", agentchat.SecretWrite{Entry: e, Value: value, Chat: c.chat}, &out); err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "covey secret: stored %s (%d bytes, encrypted)\n", out.Name, out.Size)
		return nil
	case "file":
		v, err := c.read(name)
		if err != nil {
			return err
		}
		root, err := c.filesRoot()
		if err != nil {
			return err
		}
		ttl := 10 * time.Minute
		if minutes > 0 {
			ttl = time.Duration(minutes) * time.Minute
		}
		fn := firstNonEmptyString(v.Entry.FileName, lastPart(v.Entry.Name))
		p, until, err := hubstore.WriteLeaseFile(root, fn, v.Value, ttl)
		if err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "covey secret: removed at %s\n", until.UTC().Format("15:04:05Z"))
		fmt.Println(p)
		return nil
	case "env":
		if len(rest) == 0 {
			return errors.New("covey secret env NAME -- COMMAND [ARGS...]")
		}
		v, err := c.read(name)
		if err != nil {
			return err
		}
		cmd := exec.Command(rest[0], rest[1:]...)
		cmd.Env = append(os.Environ(), parseEnvFile(v.Value)...)
		os.Exit(runChild(cmd))
	case "ssh":
		v, err := c.read(name)
		if err != nil {
			return err
		}
		os.Exit(c.ssh(v, rest))
	case "shell":
		os.Exit(c.shell(minutes, rest))
	case "lock":
		var out hubstore.Status
		if err := c.call("", http.MethodPost, agentchat.Prefix+"/hub/store/lock", map[string]string{"chat": c.chat}, &out); err != nil {
			return err
		}
		if c.chat == "" {
			fmt.Fprintln(os.Stderr, "covey secret: credentials locked on this device")
		} else {
			fmt.Fprintln(os.Stderr, "covey secret: credentials locked for this chat or terminal")
		}
	default:
		return fmt.Errorf("unknown secret command %q\n%s", op, secretUsage)
	}
	return nil
}

func lastPart(name string) string {
	if i := strings.LastIndexByte(name, '/'); i >= 0 {
		return name[i+1:]
	}
	return name
}

// parseEnvFile reads KEY=VALUE lines (export prefixes, comments and quotes allowed).
func parseEnvFile(b []byte) []string {
	var out []string
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		k, v, ok := strings.Cut(line, "=")
		k = strings.TrimSpace(k)
		if !ok || k == "" || strings.ContainsAny(k, " \t") {
			continue
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' && v[len(v)-1] == '"' || v[0] == '\'' && v[len(v)-1] == '\'') {
			v = v[1 : len(v)-1]
		}
		out = append(out, k+"="+v)
	}
	return out
}

// sshPassword takes the password from a login's value: the whole value when it is one line,
// else a "password: …" or "pass=…" line.
func sshPassword(b []byte) string {
	s := strings.TrimRight(string(b), "\r\n")
	if !strings.Contains(s, "\n") {
		return s
	}
	for _, line := range strings.Split(s, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			k, v, ok = strings.Cut(line, "=")
		}
		if ok && strings.Contains(strings.ToLower(k), "pass") {
			return strings.TrimSpace(v)
		}
	}
	return strings.TrimSpace(strings.SplitN(s, "\n", 2)[0])
}

func runChild(cmd *exec.Cmd) int {
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode()
		}
		fmt.Fprintln(os.Stderr, "covey secret:", err)
		return 127
	}
	return 0
}

// ssh connects with a stored login. A private key goes to a RAM file lease; a password reaches
// ssh through SSH_ASKPASS reading another one. Both are removed when ssh exits.
func (c *secretClient) ssh(v agentchat.SecretValue, extra []string) int {
	e := v.Entry
	if e.Host == "" {
		fmt.Fprintln(os.Stderr, "covey secret: this entry has no host; edit it in Covey (Agents → Hub → Credentials)")
		return 2
	}
	root, err := c.filesRoot()
	if err != nil {
		fmt.Fprintln(os.Stderr, "covey secret:", err)
		return 1
	}
	target := e.Host
	if e.User != "" {
		target = e.User + "@" + e.Host
	}
	args := []string{}
	if e.Port != "" {
		args = append(args, "-p", e.Port)
	}
	env := os.Environ()
	var leases []string
	defer func() {
		for _, p := range leases {
			_ = hubstore.ReleaseFile(root, p)
		}
	}()
	if bytes.Contains(v.Value, []byte("PRIVATE KEY-----")) {
		p, _, err := hubstore.WriteLeaseFile(root, "id_key", v.Value, 10*time.Minute)
		if err != nil {
			fmt.Fprintln(os.Stderr, "covey secret:", err)
			return 1
		}
		leases = append(leases, p)
		args = append(args, "-i", p, "-o", "IdentitiesOnly=yes")
	} else {
		pw, _, err := hubstore.WriteLeaseFile(root, "password", []byte(sshPassword(v.Value)+"\n"), 10*time.Minute)
		if err != nil {
			fmt.Fprintln(os.Stderr, "covey secret:", err)
			return 1
		}
		leases = append(leases, pw)
		sh, err := exec.LookPath("sh")
		if err != nil {
			sh = "/bin/sh"
		}
		script := "#!" + sh + "\nexec cat '" + strings.ReplaceAll(pw, "'", `'\''`) + "'\n"
		ap, _, err := hubstore.WriteLeaseFile(root, "askpass", []byte(script), 10*time.Minute)
		if err != nil {
			fmt.Fprintln(os.Stderr, "covey secret:", err)
			return 1
		}
		leases = append(leases, ap)
		if err := os.Chmod(ap, 0o700); err != nil {
			fmt.Fprintln(os.Stderr, "covey secret:", err)
			return 1
		}
		env = append(env, "SSH_ASKPASS="+ap, "SSH_ASKPASS_REQUIRE=force")
		if os.Getenv("DISPLAY") == "" {
			env = append(env, "DISPLAY=covey:0")
		}
		args = append(args, "-o", "PreferredAuthentications=keyboard-interactive,password", "-o", "PubkeyAuthentication=no", "-o", "NumberOfPasswordPrompts=1")
	}
	args = append(args, target)
	args = append(args, extra...)
	cmd := exec.Command("ssh", args...)
	cmd.Env = env
	return runChild(cmd)
}

// shell asks for the PIN on this terminal (never through an agent: stdin must be a terminal),
// then runs command (default the user's shell) with a grant only it and its children carry,
// and locks it again when command exits or the terminal closes.
func (c *secretClient) shell(minutes int, command []string) int {
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		fmt.Fprintln(os.Stderr, "covey secret shell asks for your PIN on a terminal; run it yourself, not through an agent")
		return 2
	}
	if len(command) == 0 {
		command = []string{firstNonEmptyString(os.Getenv("SHELL"), "/bin/sh")}
	}
	grant, code := c.askGrant(minutes)
	if grant == "" {
		return code
	}
	until := time.Now().Add(12 * time.Hour)
	if minutes > 0 && minutes <= 24*60 {
		until = time.Now().Add(time.Duration(minutes) * time.Minute)
	}
	fmt.Fprintf(os.Stderr, "Credentials unlocked for %s until %s; they lock when it exits.\n", command[0], until.Format("15:04"))
	return c.runWithGrant(exec.Command(command[0], command[1:]...), grant)
}

// askGrant reads the PIN on this terminal without echo (three tries) and returns a grant for
// one terminal, or "" and an exit code.
func (c *secretClient) askGrant(minutes int) (string, int) {
	fd := int(os.Stdin.Fd())
	var reply agentchat.UnlockReply
	for try := 0; ; try++ {
		fmt.Fprint(os.Stderr, "Covey credentials PIN: ")
		pin, err := term.ReadPassword(fd)
		fmt.Fprintln(os.Stderr)
		if err != nil {
			fmt.Fprintln(os.Stderr, "covey secret:", err)
			return "", 1
		}
		err = c.call("", http.MethodPost, agentchat.Prefix+"/hub/store/unlock",
			agentchat.UnlockRequest{PIN: string(pin), Terminal: true, Minutes: minutes}, &reply)
		clear(pin)
		if err == nil {
			return reply.Ticket, 0
		}
		fmt.Fprintln(os.Stderr, "covey secret:", err)
		if !isCode(err, "wrong_pin") || try >= 2 {
			return "", 1
		}
	}
}

// runWithGrant runs cmd on this terminal (with COVEY_SECRET_GRANT when grant is set) and locks
// the grant when it exits, or first when the terminal closes or covey is killed.
func (c *secretClient) runWithGrant(cmd *exec.Cmd, grant string) int {
	if cmd.Env == nil {
		cmd.Env = os.Environ()
	}
	lock := func() {}
	if grant != "" {
		cmd.Env = append(cmd.Env, "COVEY_SECRET_GRANT="+grant)
		lock = func() {
			_ = c.call("", http.MethodPost, agentchat.Prefix+"/hub/store/lock", map[string]string{"chat": grant}, nil)
		}
	}
	defer lock()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	// Ctrl-C and Ctrl-\ belong to the command; a closed terminal or a kill locks first.
	signal.Ignore(os.Interrupt, syscall.SIGQUIT)
	defer signal.Reset(os.Interrupt, syscall.SIGQUIT)
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGHUP, syscall.SIGTERM)
	if err := cmd.Start(); err != nil {
		signal.Stop(stop)
		fmt.Fprintln(os.Stderr, "covey:", err)
		return 127
	}
	go func() {
		sig, ok := <-stop
		if !ok {
			return
		}
		lock()
		_ = cmd.Process.Signal(sig)
	}()
	err := cmd.Wait()
	signal.Stop(stop)
	close(stop)
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "covey:", err)
		return 127
	}
	return 0
}
