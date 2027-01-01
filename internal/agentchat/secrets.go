// The Agent Hub's credential store in the chat manager: unlocking for the device or one chat (at New chat, from the chat menu, or when an agent asks through the secure PIN prompt), reads and writes for `covey secret`, use leases for rotating tokens, RAM-only file leases and the HTTP routes under /hub/store and /hub/secrets.
package agentchat

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"covey/internal/hubstore"
)

// SecretWait is an agent waiting for the owner's PIN to read a credential. Device names the
// paired device that keeps the credential (empty: this one).
type SecretWait struct {
	Name       string `json:"name"`
	Device     string `json:"device,omitempty"`
	DeviceName string `json:"device_name,omitempty"`
	Since      int64  `json:"since"`
	Until      int64  `json:"until"`
	TimedOut   bool   `json:"timed_out,omitempty"`
	// Add: the credential is not in the Agent Hub yet, and the agent waits for the owner to
	// enter it there. It never passes through the conversation.
	Add bool `json:"add,omitempty"`

	before string // the chat's status when the prompt came up
}

// SecretWaitResult describes the outcome of waiting for the owner to enter the PIN.
type SecretWaitResult struct {
	Status       string `json:"status"` // "unlocked", "timed_out", "cancelled"
	PromptShown  bool   `json:"prompt_shown"`
	PromptDevice string `json:"prompt_device,omitempty"`
	WaitedSec    int    `json:"waited_sec,omitempty"`
	Pending      bool   `json:"pending,omitempty"`
	Message      string `json:"message,omitempty"`
}

type hubState struct {
	mu       sync.Mutex
	store    *hubstore.Store
	news     chan struct{}        // closed (and replaced) at each unlock
	remoteOK map[string]time.Time // chat + "\x00" + device: an unlock went to that device for the chat
}

// errLocalOnly refuses a request from a paired device that only this device's owner may make.
var errLocalOnly = errors.New("only Covey on this device can do that")

// errHubManage refuses a paired device's change to credentials without the manage grant.
var errHubManage = errors.New("adding or editing credentials needs Agent Hub (manage) for this device")

// secretWaitMax caps how long an agent waits for the PIN.
const secretWaitMax = 5 * time.Minute

// Secrets returns the device's credential store (~/.afzl-covey/secrets).
func (m *Manager) Secrets() *hubstore.Store {
	home := m.hubPlaces().home
	dir := filepath.Join(home, ".afzl-covey", "secrets")
	m.hub.mu.Lock()
	defer m.hub.mu.Unlock()
	if m.hub.store == nil || m.hub.store.Dir() != dir {
		m.hub.store = hubstore.Open(dir, filepath.Join(m.State, "hub-device.key"))
		if m.DeviceKey != nil {
			m.hub.store.KeySource = m.DeviceKey.Source
		}
	}
	return m.hub.store
}

// secretFiles is where decrypted file leases go: tmpfs under XDG_RUNTIME_DIR when the device
// has it (Linux), else the agent's private state.
func (m *Manager) secretFiles() string {
	if d := envValue(m.Launcher.environ(), "XDG_RUNTIME_DIR"); d != "" && isDir(d) {
		return filepath.Join(d, "covey-secrets")
	}
	return filepath.Join(m.State, "secret-files")
}

// runSecrets removes file leases left from before (a crash or reboot), then keeps expiring
// unlocks and leases and encrypts what agents drop in the store's inbox.
func (m *Manager) runSecrets(ctx context.Context) {
	hubstore.SweepFiles(m.secretFiles(), true)
	tick := time.NewTicker(20 * time.Second)
	defer tick.Stop()
	for {
		st := m.Secrets()
		st.Expire()
		hubstore.SweepFiles(m.secretFiles(), false)
		_, _ = st.SweepInbox()
		select {
		case <-ctx.Done():
			hubstore.SweepFiles(m.secretFiles(), true)
			return
		case <-tick.C:
		}
	}
}

func (m *Manager) hubWatch() <-chan struct{} {
	m.hub.mu.Lock()
	defer m.hub.mu.Unlock()
	if m.hub.news == nil {
		m.hub.news = make(chan struct{})
	}
	return m.hub.news
}

func (m *Manager) hubNotify() {
	m.hub.mu.Lock()
	if m.hub.news != nil {
		close(m.hub.news)
	}
	m.hub.news = make(chan struct{})
	m.hub.mu.Unlock()
}

// grantKey names the unlock a read needs: a chat here, or a chat on a paired device.
func grantKey(peer, chat string) string {
	switch {
	case chat == "":
		return ""
	case peer != "":
		return "peer:" + peer + "/" + chat
	}
	return "chat:" + chat
}

func (m *Manager) deviceName(peer string) string {
	if peer == "" {
		h, _ := os.Hostname()
		return h
	}
	if m.PeerName != nil {
		if n := m.PeerName(peer); n != "" {
			return n
		}
	}
	return peer
}

// holder is who a use lease belongs to: the asking paired device, or this one.
func (m *Manager) holder(peer string) string {
	if peer != "" {
		return peer
	}
	if m.DeviceID != nil {
		if id := m.DeviceID(); id != "" {
			return id
		}
	}
	return "this-device"
}

func (m *Manager) setChatUnlocked(id string, on bool) {
	if s, err := m.Get(id); err == nil {
		if s.Info().HubUnlocked != on {
			s.update(func(i *Info) { i.HubUnlocked = on })
		}
	}
}

func ticketKey(peer, ticket string) string {
	return "ticket:" + peer + ":" + ticket
}

func (m *Manager) claimTicket(s *Session, ticket, peer string) {
	st := m.Secrets()
	if st.Rebind(ticketKey(peer, ticket), "chat:"+s.info.ID) {
		s.mu.Lock()
		s.info.HubUnlocked = true
		s.mu.Unlock()
		st.Log(hubstore.Activity{Action: "unlock", Chat: s.info.ID, Detail: "at New chat"})
	}
}

// endChatUnlock ends a chat's unlock when it stops or is removed.
func (m *Manager) endChatUnlock(s *Session) {
	id := s.Info().ID
	m.Secrets().Revoke("chat:" + id)
	m.hub.mu.Lock()
	for k := range m.hub.remoteOK {
		if strings.HasPrefix(k, id+"\x00") {
			delete(m.hub.remoteOK, k)
		}
	}
	m.hub.mu.Unlock()
	if s.Info().HubUnlocked {
		s.update(func(i *Info) { i.HubUnlocked = false })
	}
}

// UnlockRequest opens the store. PIN (or Recovery with NewPIN) unlocks: the whole device
// for Minutes (0: until Lock), one Chat until it stops, or a Ticket for the chat New chat is
// about to start. Device sends the PIN to that paired device for this device's Chat.
type UnlockRequest struct {
	PIN      string `json:"pin,omitempty"`
	Recovery string `json:"recovery,omitempty"`
	NewPIN   string `json:"new_pin,omitempty"`
	Chat     string `json:"chat,omitempty"`
	Device   string `json:"device,omitempty"`
	Minutes  int    `json:"minutes,omitempty"`
	Ticket   bool   `json:"ticket,omitempty"`
	// Terminal unlocks for one terminal (covey secret shell): the reply's Ticket is the grant,
	// passed to the shell as COVEY_SECRET_GRANT, for Minutes (default 12 h) or until it exits.
	Terminal bool `json:"terminal,omitempty"`
}

// UnlockReply is the store after an unlock.
type UnlockReply struct {
	Status hubstore.Status `json:"status"`
	Ticket string          `json:"ticket,omitempty"`
}

// actor identifies who supplied the PIN. grantPeer identifies where the agent runs.
func (m *Manager) unlockCredentials(ctx context.Context, req UnlockRequest, actor, grantPeer string, allowTimedStore bool) (UnlockReply, error) {
	st := m.Secrets()
	if req.Device != "" {
		if grantPeer != "" {
			return UnlockReply{}, errLocalOnly
		}
		if req.Chat == "" {
			return UnlockReply{}, fmt.Errorf("%w: unlocking another device needs a chat", ErrBadRequest)
		}
		if m.PeerJSON == nil {
			return UnlockReply{}, errors.New("paired devices are not available")
		}
		var out UnlockReply
		err := m.PeerJSON(ctx, req.Device, http.MethodPost, Prefix+"/hub/store/unlock", UnlockRequest{PIN: req.PIN, Chat: req.Chat}, &out)
		if err != nil {
			return out, err
		}
		m.hub.mu.Lock()
		if m.hub.remoteOK == nil {
			m.hub.remoteOK = map[string]time.Time{}
		}
		m.hub.remoteOK[req.Chat+"\x00"+req.Device] = time.Now()
		m.hub.mu.Unlock()
		m.onCredentialsUnlocked(req.Chat, req.Device)
		m.hubNotify()
		return out, nil
	}
	if actor != "" && (req.Chat == "" && !req.Ticket && !allowTimedStore || req.Terminal || req.Recovery != "" || req.NewPIN != "") {
		return UnlockReply{}, errLocalOnly
	}
	key, until := "", time.Time{}
	var ticket string
	switch {
	case req.Ticket:
		ticket = randHex(12)
		key, until = ticketKey(grantPeer, ticket), time.Now().Add(15*time.Minute)
	case req.Terminal:
		ticket = hubstore.TerminalPrefix + randHex(16)
		mins := req.Minutes
		if mins <= 0 || mins > 24*60 {
			mins = 12 * 60
		}
		key, until = grantKey("", ticket), time.Now().Add(time.Duration(mins)*time.Minute)
	case req.Chat != "":
		// Once unlocked for a chat, keep it open until explicit Lock or Covey agent restart.
		key = grantKey(grantPeer, req.Chat)
		if grantPeer == "" {
			if _, err := m.Get(req.Chat); err != nil {
				return UnlockReply{}, err
			}
		}
	case req.Minutes > 0:
		until = time.Now().Add(time.Duration(req.Minutes) * time.Minute)
	}
	var err error
	if req.Recovery != "" {
		err = st.Recover(req.Recovery, req.NewPIN, key, until)
	} else {
		err = st.Unlock(req.PIN, key, until)
	}
	act := hubstore.Activity{Action: "unlock", Chat: logChat(req.Chat)}
	if actor != "" {
		act.Device = m.deviceName(actor)
	}
	if err != nil {
		if errors.Is(err, hubstore.ErrWrongPIN) || errors.Is(err, hubstore.ErrWrongKey) {
			act.Action = "wrong_pin"
			st.Log(act)
		}
		return UnlockReply{}, err
	}
	switch {
	case req.Recovery != "":
		act.Detail = "recovery key"
	case req.Ticket:
		act.Detail = "for a new chat"
	case req.Terminal:
		act.Detail = "for a terminal"
	case req.Chat == "" && req.Minutes > 0:
		act.Detail = strconv.Itoa(req.Minutes) + " min"
	case req.Chat == "":
		act.Detail = "until Lock"
	}
	st.Log(act)
	if grantPeer == "" && req.Chat != "" {
		m.setChatUnlocked(req.Chat, true)
	}
	if grantPeer == "" && !req.Ticket && !req.Terminal {
		m.onCredentialsUnlocked(req.Chat, "")
	}
	m.hubNotify()
	return UnlockReply{Status: st.Status(), Ticket: ticket}, nil
}

// onCredentialsUnlocked clears any pending SecretWait card matching this unlock and, if the
// prompt had timed out and the chat is now idle/sleeping, wakes it with a resume message.
func (m *Manager) onCredentialsUnlocked(chatID, remoteDevice string) {
	var sessions []*Session
	if chatID != "" {
		if s, err := m.Get(chatID); err == nil {
			sessions = []*Session{s}
		}
	} else {
		m.mu.Lock()
		for _, s := range m.sessions {
			sessions = append(sessions, s)
		}
		m.mu.Unlock()
	}
	for _, s := range sessions {
		info := s.Info()
		w := info.SecretWait
		if w == nil || w.Device != remoteDevice || w.Add {
			continue
		}
		if remoteDevice == "" {
			s.update(func(i *Info) { i.HubUnlocked = true })
		}
		msg := "Credentials are now unlocked for this chat. You can continue."
		if name := strings.TrimSpace(w.Name); name != "" {
			msg = fmt.Sprintf("Credentials are now unlocked for this chat (requested: %s). You can continue.", name)
		}
		m.endSecretWait(s, w, msg)
	}
}

// onCredentialAdded ends the prompts that asked the owner to enter credential name.
func (m *Manager) onCredentialAdded(name string) {
	m.mu.Lock()
	sessions := make([]*Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		sessions = append(sessions, s)
	}
	m.mu.Unlock()
	for _, s := range sessions {
		if w := s.Info().SecretWait; w != nil && w.Add && w.Name == name {
			m.endSecretWait(s, w, fmt.Sprintf("The owner saved the credential %s in the Agent Hub. You can continue.", name))
		}
	}
}

// endSecretWait takes the prompt away once the owner did what it asked for. An agent that
// stopped waiting for it meanwhile gets msg.
func (m *Manager) endSecretWait(s *Session, w *SecretWait, msg string) {
	s.update(func(i *Info) {
		if i.SecretWait == w {
			i.SecretWait = nil
		}
	})
	if s.Info().SecretWait == nil {
		s.afterSecretWait(w)
	}
	m.resolved(s)
	if w.TimedOut && !s.quiet {
		if cur := s.Info(); !cur.busy() && cur.Status != StatusStarting {
			go func() {
				if err := m.Prompt(cur.ID, msg); err != nil {
					s.upsert(Item{ID: "n-" + newID(), Kind: KindNotice, Text: "Credentials are ready, but the agent could not resume automatically — send a message to continue."})
				}
			}()
		}
	}
}

// afterSecretWait gives the chat back the status it had before prompt w. An idle chat must not
// stay "working": it would never hear that a credential it asked for is there.
func (s *Session) afterSecretWait(w *SecretWait) {
	i := s.Info()
	if i.Status != StatusWaiting || s.openRequests() > 0 {
		return
	}
	switch {
	case w.before == StatusWorking:
		s.setStatus(StatusWorking, "Working")
	case i.Live:
		s.setStatus(StatusIdle, "")
	default:
		s.setStatus(StatusSleeping, "")
	}
}

// HubLock locks one chat (or one paired device's chat), or the whole store.
func (m *Manager) HubLock(chat, peer string) hubstore.Status {
	st := m.Secrets()
	if chat != "" {
		st.Revoke(grantKey(peer, chat))
		if peer == "" && !isTerminal(chat) {
			m.setChatUnlocked(chat, false)
		}
	} else {
		st.Lock()
		for _, i := range m.List() {
			if i.HubUnlocked {
				m.setChatUnlocked(i.ID, false)
			}
		}
	}
	st.Log(hubstore.Activity{Action: "lock", Chat: logChat(chat), Device: map[bool]string{true: m.deviceName(peer)}[peer != ""]})
	return st.Status()
}

// isTerminal reports whether chat is a terminal's grant (covey secret shell), not a chat.
func isTerminal(chat string) bool { return strings.HasPrefix(chat, hubstore.TerminalPrefix) }

// logChat names a chat for the activity log; a terminal's grant is a secret, so it is not kept.
func logChat(chat string) string {
	if isTerminal(chat) {
		return "terminal"
	}
	return chat
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// remoteUnlocked reports (and forgets) that the owner sent a PIN to device for chat.
func (m *Manager) remoteUnlocked(chat, device string, forget bool) bool {
	m.hub.mu.Lock()
	defer m.hub.mu.Unlock()
	k := chat + "\x00" + device
	_, ok := m.hub.remoteOK[k]
	if forget {
		delete(m.hub.remoteOK, k)
	}
	return ok
}

// AwaitPIN shows the secure PIN prompt in a chat and waits until the owner unlocks the
// credential for it (here, or on device for a credential kept there).
func (m *Manager) AwaitPIN(ctx context.Context, chat, name, device string, wait time.Duration) error {
	_, err := m.AwaitPINResult(ctx, chat, name, device, wait)
	return err
}

// AwaitPINResult is AwaitPIN with structured outcome details. If the wait times out without an
// unlock, the PIN prompt stays open in Covey (TimedOut: true) so the owner can still enter the
// PIN later and wake the idle chat.
func (m *Manager) AwaitPINResult(ctx context.Context, chat, name, device string, wait time.Duration) (SecretWaitResult, error) {
	return m.awaitSecret(ctx, chat, name, device, false, wait)
}

// AwaitCredential asks the owner, in the chat, to enter a credential the Agent Hub does not
// have, and waits until it is there. Its value goes from the owner's screen to the store.
func (m *Manager) AwaitCredential(ctx context.Context, chat, name string, wait time.Duration) (SecretWaitResult, error) {
	if !hubstore.ValidName(name) {
		return SecretWaitResult{Status: "error", Message: hubstore.ErrBadName.Error()}, hubstore.ErrBadName
	}
	return m.awaitSecret(ctx, chat, name, "", true, wait)
}

func (m *Manager) awaitSecret(ctx context.Context, chat, name, device string, add bool, wait time.Duration) (SecretWaitResult, error) {
	s, err := m.Get(chat)
	if err != nil {
		return SecretWaitResult{Status: "error", Message: err.Error()}, err
	}
	wait = min(max(wait, time.Second), secretWaitMax)
	st := m.Secrets()
	got := "unlocked"
	if add {
		got = "added"
	}
	ready := func() bool {
		if add {
			_, err := st.Find(name)
			return err == nil
		}
		if device != "" {
			return m.remoteUnlocked(chat, device, false)
		}
		return st.Allowed(grantKey("", chat))
	}
	if device != "" {
		m.remoteUnlocked(chat, device, true) // the agent was just refused there
	} else if ready() {
		return SecretWaitResult{Status: got}, nil
	}
	now := time.Now()
	w := &SecretWait{Name: name, Add: add, Since: now.UnixMilli(), Until: now.Add(wait).UnixMilli()}
	if device != "" {
		w.Device, w.DeviceName = device, m.deviceName(device)
	}
	prevStatus := s.Info().Status
	w.before = prevStatus
	s.update(func(i *Info) { i.SecretWait = w })
	if prevStatus == StatusWorking || prevStatus == StatusIdle || prevStatus == StatusStarting {
		if add {
			s.setStatus(StatusWaiting, "Needs a credential")
		} else {
			s.setStatus(StatusWaiting, "Needs your PIN")
		}
	}
	info := s.Info()
	promptShown := false
	promptDevice := ""
	if m.OnAttention != nil && !s.quiet {
		promptShown = true
		promptDevice = m.deviceName(info.Operator)
		body := "Enter your PIN so it can read " + name
		if w.DeviceName != "" {
			body += " on " + w.DeviceName
		}
		if add {
			body = "Enter " + name + " in Covey. The agent never sees it in the chat"
		}
		m.attention(s, Attention{Info: info, Title: "Needs a credential", Body: body, Waiting: true, Request: "secret"})
	}
	finishUnlocked := func() SecretWaitResult {
		s.update(func(i *Info) {
			if i.SecretWait == w {
				i.SecretWait = nil
			}
		})
		s.afterSecretWait(w)
		m.resolved(s)
		return SecretWaitResult{
			Status:       got,
			PromptShown:  promptShown,
			PromptDevice: promptDevice,
			WaitedSec:    int(time.Since(now).Round(time.Second) / time.Second),
		}
	}
	leavePending := func(status, reason string) SecretWaitResult {
		s.update(func(i *Info) {
			if i.SecretWait == w {
				cp := *w
				cp.TimedOut = true
				i.SecretWait = &cp
			}
		})
		s.afterSecretWait(w)
		return SecretWaitResult{
			Status:       status,
			PromptShown:  promptShown,
			PromptDevice: promptDevice,
			WaitedSec:    int(time.Since(now).Round(time.Second) / time.Second),
			Pending:      true,
			Message:      reason,
		}
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		news := m.hubWatch()
		if ready() {
			return finishUnlocked(), nil
		}
		select {
		case <-news:
		case <-timer.C:
			target := "Covey"
			if promptDevice != "" {
				target = promptDevice
			}
			msg := fmt.Sprintf("PIN prompt was shown on %s and stays open in Covey, but nobody entered the PIN within %s; if the owner unlocks after this turn ends, Covey will message this chat.", target, wait.Round(time.Second))
			if !promptShown {
				msg = fmt.Sprintf("nobody entered the PIN within %s; the PIN prompt stays open in Covey and will message this chat if unlocked while idle.", wait.Round(time.Second))
			}
			if add {
				msg = fmt.Sprintf("the owner did not enter %s within %s; the prompt stays open in the chat, and Covey messages this chat once it is saved.", name, wait.Round(time.Second))
				return leavePending("timed_out", msg), fmt.Errorf("%w: %s", hubstore.ErrNotFound, msg)
			}
			return leavePending("timed_out", msg), fmt.Errorf("%w: %s", hubstore.ErrLocked, msg)
		case <-ctx.Done():
			msg := "waiting was cancelled; the prompt stays open in Covey."
			return leavePending("cancelled", msg), ctx.Err()
		}
	}
}

// SecretRead is a request to read a credential.
type SecretRead struct {
	Name    string `json:"name"`
	Chat    string `json:"chat,omitempty"`
	Wait    int    `json:"wait,omitempty"`    // seconds to wait for the PIN (this device only)
	Minutes int    `json:"minutes,omitempty"` // a lease's length
}

// SecretValue is a credential with its value.
type SecretValue struct {
	Entry hubstore.Entry  `json:"entry"`
	Value []byte          `json:"value"`
	Lease *hubstore.Lease `json:"lease,omitempty"`
	Path  string          `json:"path,omitempty"`  // a file lease
	Until int64           `json:"until,omitempty"` // when the file lease ends
}

// ReadSecret returns a credential's value when the device or the chat is unlocked, asking
// for the PIN in the chat when req.Wait allows. A rotating token another device holds fails.
func (m *Manager) ReadSecret(ctx context.Context, req SecretRead, peer string) (SecretValue, error) {
	st := m.Secrets()
	e, err := st.Find(req.Name)
	if err != nil {
		return SecretValue{}, err
	}
	if !st.Allowed(grantKey(peer, req.Chat)) {
		if peer != "" || req.Chat == "" || req.Wait <= 0 || isTerminal(req.Chat) {
			return SecretValue{}, hubstore.ErrLocked
		}
		if err := m.AwaitPIN(ctx, req.Chat, req.Name, "", time.Duration(req.Wait)*time.Second); err != nil {
			return SecretValue{}, err
		}
	}
	if e.Rotating {
		if err := st.CheckUse(req.Name, m.holder(peer)); err != nil {
			return SecretValue{}, err
		}
	}
	e, v, err := st.Value(req.Name)
	if err != nil {
		return SecretValue{}, err
	}
	act := hubstore.Activity{Action: "read", Name: req.Name, Chat: logChat(req.Chat)}
	if peer != "" {
		act.Device = m.deviceName(peer)
	}
	st.Log(act)
	return SecretValue{Entry: e, Value: v}, nil
}

// LeaseSecret takes (or renews) the use lease on a rotating token and returns its value.
func (m *Manager) LeaseSecret(ctx context.Context, req SecretRead, peer string) (SecretValue, error) {
	st := m.Secrets()
	ttl := 30 * time.Minute
	if req.Minutes > 0 {
		ttl = time.Duration(min(req.Minutes, 12*60)) * time.Minute
	}
	// Check the PIN (and wait for it) before taking the lease, so a refused read holds nothing.
	if !st.Allowed(grantKey(peer, req.Chat)) {
		if peer != "" || req.Chat == "" || req.Wait <= 0 || isTerminal(req.Chat) {
			return SecretValue{}, hubstore.ErrLocked
		}
		if err := m.AwaitPIN(ctx, req.Chat, req.Name, "", time.Duration(req.Wait)*time.Second); err != nil {
			return SecretValue{}, err
		}
	}
	l, err := st.TakeLease(req.Name, m.holder(peer), m.deviceName(peer), logChat(req.Chat), ttl)
	if err != nil {
		return SecretValue{}, err
	}
	v, err := m.ReadSecret(ctx, SecretRead{Name: req.Name, Chat: req.Chat}, peer)
	if err != nil {
		_ = st.ReleaseLease(req.Name, m.holder(peer), false)
		return SecretValue{}, err
	}
	v.Lease = &l
	return v, nil
}

// ReleaseSecret ends the asking device's use lease (the owner here may end anyone's).
func (m *Manager) ReleaseSecret(name, peer string, force bool) error {
	st := m.Secrets()
	err := st.ReleaseLease(name, m.holder(peer), force && peer == "")
	if err == nil {
		st.Log(hubstore.Activity{Action: "release", Name: name, Device: map[bool]string{true: m.deviceName(peer)}[peer != ""]})
	}
	return err
}

// SecretFile writes a credential to a RAM-only file lease and returns its path.
func (m *Manager) SecretFile(ctx context.Context, req SecretRead, peer string) (SecretValue, error) {
	if peer != "" {
		return SecretValue{}, errLocalOnly
	}
	v, err := m.ReadSecret(ctx, req, "")
	if err != nil {
		return SecretValue{}, err
	}
	ttl := 10 * time.Minute
	if req.Minutes > 0 {
		ttl = time.Duration(min(req.Minutes, 24*60)) * time.Minute
	}
	name := v.Entry.FileName
	if name == "" {
		name = filepath.Base(v.Entry.Name)
	}
	p, until, err := hubstore.WriteLeaseFile(m.secretFiles(), name, v.Value, ttl)
	if err != nil {
		return SecretValue{}, err
	}
	return SecretValue{Entry: v.Entry, Path: p, Until: until.UnixMilli()}, nil
}

// SecretWrite adds or replaces a credential. Value nil keeps the old value. A paired device
// may write back a rotating token only while it holds the lease (or nobody does).
type SecretWrite struct {
	Entry hubstore.Entry `json:"entry"`
	Value []byte         `json:"value,omitempty"`
	Chat  string         `json:"chat,omitempty"`
}

// WriteSecret stores a credential (no PIN needed: values are sealed to the store's key).
func (m *Manager) WriteSecret(req SecretWrite, peer string) (hubstore.Entry, error) {
	st := m.Secrets()
	old, err := st.Find(req.Entry.Name)
	switch {
	case err == nil:
		if old.Rotating || req.Entry.Rotating {
			if err := st.CheckUse(old.Name, m.holder(peer)); err != nil {
				return hubstore.Entry{}, err
			}
		}
		if peer != "" {
			// A device writing back changes the value only; the owner describes the entry.
			if req.Value == nil {
				return old, nil
			}
			req.Entry = old
		}
	case !errors.Is(err, hubstore.ErrNotFound):
		return hubstore.Entry{}, err
	}
	e, err := st.Put(req.Entry, req.Value)
	if err != nil {
		return e, err
	}
	act := hubstore.Activity{Action: "write", Name: e.Name, Chat: logChat(req.Chat)}
	if peer != "" {
		act.Device = m.deviceName(peer)
	}
	st.Log(act)
	m.hubNotify()
	m.onCredentialAdded(e.Name)
	m.kickServerSync()
	return e, nil
}

// DeleteSecret removes a credential (this device's owner only).
func (m *Manager) DeleteSecret(name, peer string) error {
	if peer != "" {
		return errLocalOnly
	}
	st := m.Secrets()
	if err := st.Delete(name); err != nil {
		return err
	}
	st.Log(hubstore.Activity{Action: "delete", Name: name})
	m.kickServerSync()
	return nil
}

// ImportSecrets copies the plaintext secrets folder (~/.config/agent-secrets) into the store.
// With remove, each plain file whose stored value then reads back identical is deleted (the
// store must be unlocked on this device); files other tools reach through a symlinked
// folder stay.
func (m *Manager) ImportSecrets(peer string, remove bool) (hubstore.ImportResult, error) {
	if peer != "" {
		return hubstore.ImportResult{}, errLocalOnly
	}
	src := m.hubPlaces().secrets
	if src == "" {
		return hubstore.ImportResult{Added: []string{}, Skipped: []string{}}, nil
	}
	st := m.Secrets()
	if remove && !st.Allowed("") {
		return hubstore.ImportResult{}, hubstore.ErrLocked
	}
	res, err := st.Import(src)
	if err != nil || !remove {
		return res, err
	}
	err = st.RemoveImported(src, &res)
	return res, err
}

// HubDevice is a paired device `covey secret --device` may name.
type HubDevice struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (m *Manager) hubDevices() []HubDevice {
	out := []HubDevice{}
	if m.PeerIDs == nil {
		return out
	}
	for _, id := range m.PeerIDs() {
		out = append(out, HubDevice{ID: id, Name: m.deviceName(id)})
	}
	return out
}

// secretRoutes serves the store's API.
// Chat credential controls are for a session hosted here. The Agent Hub's
// separate peer/chat grants are for an agent running on another device.
func (m *Manager) chatCredentialRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+Prefix+"/sessions/credentials", func(w http.ResponseWriter, r *http.Request) {
		send(w, map[string]any{"status": m.Secrets().Status()})
	})
	mux.HandleFunc(Prefix+"/sessions/{id}/credentials", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		s, err := m.Get(id)
		if err != nil {
			fail(w, err)
			return
		}
		switch r.Method {
		case http.MethodGet:
			send(w, map[string]any{"status": m.Secrets().Status(), "chat_unlocked": m.Secrets().Granted(grantKey("", id))})
		case http.MethodPost:
			var req UnlockRequest
			if !decode(w, r, &req) {
				return
			}
			peer := r.Header.Get(PeerHeader)
			if peer != "" && (req.Recovery != "" || req.NewPIN != "") {
				fail(w, errLocalOnly)
				return
			}
			if peer != "" && req.Device != "" {
				wait := s.Info().SecretWait
				if wait == nil || wait.Device != req.Device || (wait.Until <= nowMS() && !wait.TimedOut) {
					fail(w, fmt.Errorf("%w: this chat is no longer waiting for a PIN on that device", ErrBadRequest))
					return
				}
			}
			out, err := m.unlockCredentials(r.Context(), UnlockRequest{
				Chat: id, PIN: req.PIN, Device: req.Device, Recovery: req.Recovery, NewPIN: req.NewPIN,
			}, peer, "", false)
			reply(w, out, err)
		case http.MethodDelete:
			send(w, map[string]any{"status": m.HubLock(id, "")})
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	})
}

func (m *Manager) secretRoutes(mux *http.ServeMux) {
	peerOf := func(r *http.Request) string { return r.Header.Get(PeerHeader) }
	mux.HandleFunc("GET "+Prefix+"/hub/store", func(w http.ResponseWriter, r *http.Request) {
		st := m.Secrets()
		chat := r.URL.Query().Get("chat")
		out := map[string]any{"status": st.Status(), "inbox": st.InboxDir(), "files": m.secretFiles()}
		out["can_unlock_chat"] = true
		if chat != "" {
			until, scope, ok := st.GrantInfo(grantKey(peerOf(r), chat))
			out["chat_unlocked"] = ok
			if ok {
				out["unlock_scope"] = scope
				if !until.IsZero() {
					out["chat_unlock_until"] = until.UnixMilli()
				}
			}
		}
		if src := m.hubPlaces().secrets; src != "" {
			out["import_from"] = src
		}
		send(w, out)
	})
	mux.HandleFunc("POST "+Prefix+"/hub/store/setup", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			PIN string `json:"pin"`
		}
		if !decode(w, r, &req) {
			return
		}
		if peerOf(r) != "" {
			fail(w, errLocalOnly)
			return
		}
		st := m.Secrets()
		rec, err := st.Setup(req.PIN)
		if err == nil {
			st.Log(hubstore.Activity{Action: "setup"})
			m.kickServerSync()
		}
		reply(w, map[string]any{"recovery_key": rec, "status": st.Status()}, err)
	})
	mux.HandleFunc("POST "+Prefix+"/hub/store/unlock", func(w http.ResponseWriter, r *http.Request) {
		var req UnlockRequest
		if !decode(w, r, &req) {
			return
		}
		peer := peerOf(r)
		timedStore := peer != "" && req.Chat == "" && !req.Ticket &&
			r.Header.Get(HubAccessHeader) == "manage" && req.Minutes > 0 && req.Minutes <= 480
		out, err := m.unlockCredentials(r.Context(), req, peer, peer, timedStore)
		reply(w, out, err)
	})
	mux.HandleFunc("POST "+Prefix+"/hub/store/lock", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Chat string `json:"chat"`
		}
		if b, _ := io.ReadAll(io.LimitReader(r.Body, 4096)); len(bytes.TrimSpace(b)) > 0 {
			if err := json.Unmarshal(b, &req); err != nil {
				fail(w, errors.Join(ErrBadRequest, err))
				return
			}
		}
		send(w, map[string]any{"status": m.HubLock(req.Chat, peerOf(r))})
	})
	mux.HandleFunc("POST "+Prefix+"/hub/store/pin", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			PIN    string `json:"pin"`
			NewPIN string `json:"new_pin"`
		}
		if !decode(w, r, &req) {
			return
		}
		if peerOf(r) != "" {
			fail(w, errLocalOnly)
			return
		}
		st := m.Secrets()
		err := st.ChangePIN(req.PIN, req.NewPIN)
		if err == nil {
			st.Log(hubstore.Activity{Action: "change_pin"})
		}
		reply(w, map[string]any{"status": st.Status()}, err)
	})
	mux.HandleFunc("GET "+Prefix+"/hub/secrets", func(w http.ResponseWriter, r *http.Request) {
		st := m.Secrets()
		list, err := st.List()
		if list == nil {
			list = []hubstore.Entry{}
		}
		leases := st.Leases()
		if leases == nil {
			leases = []hubstore.Lease{}
		}
		reply(w, map[string]any{"entries": list, "leases": leases}, err)
	})
	mux.HandleFunc("GET "+Prefix+"/hub/secrets/item", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		wait, _ := strconv.Atoi(q.Get("wait"))
		v, err := m.ReadSecret(r.Context(), SecretRead{Name: q.Get("name"), Chat: q.Get("chat"), Wait: wait}, peerOf(r))
		reply(w, v, err)
	})
	mux.HandleFunc("POST "+Prefix+"/hub/secrets/item", func(w http.ResponseWriter, r *http.Request) {
		var req SecretWrite
		if !decode(w, r, &req) {
			return
		}
		peer := peerOf(r)
		if peer != "" && r.Header.Get(HubAccessHeader) != "manage" && !m.mayWriteBack(req, peer) {
			fail(w, errHubManage)
			return
		}
		e, err := m.WriteSecret(req, peer)
		reply(w, e, err)
	})
	mux.HandleFunc("DELETE "+Prefix+"/hub/secrets/item", func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]string{"status": "deleted"}, m.DeleteSecret(r.URL.Query().Get("name"), peerOf(r)))
	})
	mux.HandleFunc("POST "+Prefix+"/hub/secrets/lease", func(w http.ResponseWriter, r *http.Request) {
		var req SecretRead
		if !decode(w, r, &req) {
			return
		}
		v, err := m.LeaseSecret(r.Context(), req, peerOf(r))
		reply(w, v, err)
	})
	mux.HandleFunc("DELETE "+Prefix+"/hub/secrets/lease", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		reply(w, map[string]string{"status": "released"}, m.ReleaseSecret(q.Get("name"), peerOf(r), q.Get("force") == "1"))
	})
	mux.HandleFunc("POST "+Prefix+"/hub/secrets/file", func(w http.ResponseWriter, r *http.Request) {
		var req SecretRead
		if !decode(w, r, &req) {
			return
		}
		v, err := m.SecretFile(r.Context(), req, peerOf(r))
		reply(w, v, err)
	})
	mux.HandleFunc("DELETE "+Prefix+"/hub/secrets/file", func(w http.ResponseWriter, r *http.Request) {
		if peerOf(r) != "" {
			fail(w, errLocalOnly)
			return
		}
		err := hubstore.ReleaseFile(m.secretFiles(), r.URL.Query().Get("path"))
		if err != nil {
			err = errors.Join(ErrBadRequest, err)
		}
		reply(w, map[string]string{"status": "removed"}, err)
	})
	mux.HandleFunc("POST "+Prefix+"/hub/secrets/import", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Remove bool `json:"remove"`
		}
		if b, _ := io.ReadAll(io.LimitReader(r.Body, 4096)); len(bytes.TrimSpace(b)) > 0 {
			if err := json.Unmarshal(b, &req); err != nil {
				fail(w, errors.Join(ErrBadRequest, err))
				return
			}
		}
		res, err := m.ImportSecrets(peerOf(r), req.Remove)
		reply(w, res, err)
	})
	mux.HandleFunc("GET "+Prefix+"/hub/activity", func(w http.ResponseWriter, r *http.Request) {
		list := m.Secrets().Recent(300)
		if list == nil {
			list = []hubstore.Activity{}
		}
		send(w, map[string]any{"activity": list})
	})
	mux.HandleFunc("GET "+Prefix+"/hub/devices", func(w http.ResponseWriter, r *http.Request) {
		send(w, map[string]any{"devices": m.hubDevices()})
	})
	// `covey secret --device` was refused there while locked: show the PIN prompt here and wait.
	mux.HandleFunc("POST "+Prefix+"/sessions/{id}/secret-wait", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Name   string `json:"name"`
			Device string `json:"device"`
			Add    bool   `json:"add"`
			Wait   int    `json:"wait"`
		}
		if !decode(w, r, &req) {
			return
		}
		if peerOf(r) != "" {
			fail(w, errLocalOnly)
			return
		}
		wait := time.Duration(max(req.Wait, 1)) * time.Second
		res, err := m.awaitSecret(r.Context(), r.PathValue("id"), req.Name, req.Device, req.Add, wait)
		if err != nil {
			if code, status, ok := secretError(err); ok {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code":          code,
					"message":       firstNonEmpty(res.Message, err.Error()),
					"status":        res.Status,
					"prompt_shown":  res.PromptShown,
					"prompt_device": res.PromptDevice,
					"waited_sec":    res.WaitedSec,
					"pending":       res.Pending,
				})
				return
			}
			fail(w, err)
			return
		}
		send(w, res)
	})
}

// secretError maps the store's errors to replies; ok is false for other errors.
func secretError(err error) (code string, status int, ok bool) {
	var we *hubstore.WaitError
	var iu *hubstore.InUseError
	switch {
	case errors.Is(err, hubstore.ErrLocked):
		return "hub_locked", http.StatusLocked, true
	case errors.Is(err, hubstore.ErrWrongPIN):
		return "wrong_pin", http.StatusUnauthorized, true
	case errors.Is(err, hubstore.ErrWrongKey):
		return "wrong_recovery_key", http.StatusUnauthorized, true
	case errors.As(err, &we):
		return "pin_wait", http.StatusTooManyRequests, true
	case errors.As(err, &iu):
		return "in_use", http.StatusConflict, true
	case errors.Is(err, hubstore.ErrNoStore):
		return "hub_not_set_up", http.StatusNotFound, true
	case errors.Is(err, hubstore.ErrRecovery):
		return "hub_needs_recovery", http.StatusConflict, true
	case errors.Is(err, hubstore.ErrNotFound):
		return "no_credential", http.StatusNotFound, true
	case errors.Is(err, hubstore.ErrExists), errors.Is(err, hubstore.ErrBadName), errors.Is(err, hubstore.ErrWeakPIN), errors.Is(err, hubstore.ErrTooBig), errors.Is(err, hubstore.ErrBadKind):
		return "bad_request", http.StatusBadRequest, true
	case errors.Is(err, errLocalOnly):
		return "local_only", http.StatusForbidden, true
	case errors.Is(err, errHubManage):
		return "hub_access_required", http.StatusForbidden, true
	}
	return "", 0, false
}

type hubEntry = hubstore.Entry

// mayWriteBack: a paired device without the manage grant may only write a refreshed value
// back to an existing rotating credential whose use lease it holds.
func (m *Manager) mayWriteBack(req SecretWrite, peer string) bool {
	st := m.Secrets()
	old, err := st.Find(req.Entry.Name)
	if err != nil || !old.Rotating || req.Value == nil {
		return false
	}
	return st.CheckUse(old.Name, m.holder(peer)) == nil
}

// geminiKey is the Agent Hub's gemini/api-key for voice transcription, when the store is
// unlocked on this device; empty otherwise (transcription then falls back to agy).
func (m *Manager) geminiKey() string {
	st := m.Secrets()
	if !st.Exists() || !st.Allowed("") {
		return ""
	}
	_, v, err := st.Value("gemini/api-key")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(v))
}
