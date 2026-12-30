// Inside an add-on's separate program: `agent-program ID …` runs the add-on's part of the background agent for the Covey that started it and serves its peer routes on the private socket passed as file 3.
package main

import (
	"context"
	"covey/internal/auth"
	"covey/internal/client"
	"covey/internal/links"
	"covey/internal/platform"
	"covey/internal/server"
	"covey/internal/storage"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"sync"
	"syscall"
	"time"
)

// programLANEnv holds the first programMessage: Covey's network when it starts a program.
const programLANEnv = "COVEY_PROGRAM_LAN"

// programSession is the program's side of its conversation with Covey on stdin and stdout.
type programSession struct {
	id string
	mu sync.Mutex
	// androidState is the state folder when sockets must follow the app's network choice.
	androidState string
	lan          liveLAN
	out          sync.Mutex
}

func (p *programSession) route() (string, string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lan.Interface, p.lan.CIDR
}

func (p *programSession) report(m programMessage) {
	p.out.Lock()
	defer p.out.Unlock()
	_ = json.NewEncoder(os.Stdout).Encode(m)
}

// agentProgram: agent-program ID AGENT-ARGUMENTS…
func agentProgram(args []string) error {
	if len(args) < 1 || !builtIn[args[0]] {
		return errors.New("this program does not contain that add-on")
	}
	if err := platform.BindNetwork(); err != nil {
		return err
	}
	sess := &programSession{id: args[0]}
	var first programMessage
	if err := json.Unmarshal([]byte(os.Getenv(programLANEnv)), &first); err != nil || first.LAN == nil {
		return errors.New("agent-program is started by Covey")
	}
	sess.network(first)
	_ = os.Unsetenv(programLANEnv)
	os.Args = append([]string{os.Args[0]}, args[1:]...)
	f := parseAgentFlags()
	if *f.state == "" {
		return errors.New("--state required")
	}
	if runtime.GOOS == "android" && *f.followAndroid {
		sess.androidState = *f.state
	}
	file := os.NewFile(3, "covey")
	ln, err := net.FileListener(file)
	if err != nil {
		return errors.New("agent-program is started by Covey")
	}
	file.Close()
	s, err := storage.Open(*f.state)
	if err != nil {
		return err
	}
	defer s.Close()
	id, err := auth.Load(s, *f.name)
	if err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	go watchModuleChanges(ctx, *f.state, s)
	env := newAgentEnv(ctx, f, s, id, sess.route)
	defer env.close()
	env.deliver = func(c net.Conn, in links.Incoming) { _ = links.Deliver(linkIncomingPath(env.state), in, c) }
	wait := env.startServices(nil)
	if first.Activity != nil {
		agentActivity.adopt(*first.Activity)
	}
	if sess.id != relayLink { // it follows the agent's activity itself
		go sess.reportBusy(ctx)
	}
	if part, ok := linkParts[sess.id]; ok {
		ln = links.Serve(ctx, ln, linkServer{part: part, env: env})
	}
	srv := env.server()
	// Terminals and other upgraded connections outlive their request.
	hs := &http.Server{Handler: srv.ProgramHandler(), ReadHeaderTimeout: 10 * time.Second,
		BaseContext: func(net.Listener) context.Context { return ctx }}
	go func() {
		defer cancel() // Covey ended or asked to stop
		sess.listen(json.NewDecoder(os.Stdin))
	}()
	done := make(chan struct{})
	go func() {
		defer close(done)
		<-ctx.Done()
		stop, end := context.WithTimeout(context.Background(), 2*time.Second)
		defer end()
		if hs.Shutdown(stop) != nil {
			_ = hs.Close()
		}
	}()
	err = hs.Serve(ln)
	cancel()
	<-done
	finished := make(chan struct{})
	go func() { wait(); close(finished) }()
	select {
	case <-finished:
	case <-time.After(6 * time.Second):
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// listen handles Covey's messages until its end closes or this program may stop.
func (p *programSession) listen(dec *json.Decoder) {
	for {
		var m programMessage
		if dec.Decode(&m) != nil {
			return
		}
		switch {
		case m.LAN != nil:
			p.network(m)
		case m.Activity != nil:
			agentActivity.adopt(*m.Activity)
		case len(m.Key) > 0:
			forwardDeviceKey(m.Key)
		case m.Idle:
			if p.working() {
				p.report(programMessage{Stay: true})
				continue
			}
			return
		}
	}
}

func (p *programSession) network(m programMessage) {
	if p.androidState != "" && m.Changed {
		if route, err := readAndroidAgentRoute(p.androidState); err == nil {
			_ = route.useNetwork()
		}
	}
	client.SetAnnounce(m.Announce)
	p.mu.Lock()
	p.lan = *m.LAN
	p.mu.Unlock()
	if m.Changed {
		lanChanged(*m.LAN)
	}
}

func (p *programSession) working() bool {
	if server.LiveSessions() > 0 || agentActivity.working() {
		return true
	}
	for _, svc := range agentServices {
		if svc.busy != nil && svc.busy() {
			return true
		}
	}
	return false
}

// reportBusy tells Covey when the add-on starts or stops work that keeps the device awake.
func (p *programSession) reportBusy(ctx context.Context) {
	last := false
	for {
		busy := agentActivity.working()
		if busy != last {
			last = busy
			p.report(programMessage{Busy: &busy})
		}
		var again <-chan time.Time
		if busy {
			again = time.After(5 * time.Second)
		}
		select {
		case <-ctx.Done():
			return
		case <-agentActivity.kick:
		case <-again:
		}
	}
}

// programFeaturesCommand answers which capabilities this program's add-on can offer now.
func programFeaturesCommand(state string) error {
	list := []string{}
	for _, svc := range agentServices {
		if svc.features != nil {
			list = append(list, svc.features(state)...)
		}
	}
	return json.NewEncoder(os.Stdout).Encode(list)
}

// forwardDeviceKey takes the app's answer to the hub device key question: the Agents add-on's code
// when built in, else its program.
var forwardDeviceKey = func(line []byte) {
	fmt.Fprintln(os.Stderr, `{"hub_device_key_status":"Agents is not installed"}`)
}
