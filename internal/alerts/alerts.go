// Package alerts carries "an agent needs you" alerts between paired devices: the alert format, the private outbox and inbox, the received-alert history and hook parsers.
package alerts

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// Path is the mTLS route that receives an alert from a paired device.
const Path = "/v1/alerts"

// Feature is advertised in /v1/device by agents that accept alerts.
const Feature = "agent-alerts-v1"

// ACLResource is the access a sender needs: alerts are short texts, so they follow the
// device's "Send text" permission.
const ACLResource = "share:text"

// Kinds of alert, in the order a person usually cares about them.
const (
	KindApproval = "approval"
	KindQuestion = "question"
	KindDone     = "done"
	KindFailed   = "failed"
	KindInfo     = "info"
	// KindAttention calls the owner at once: a looping chat stopped by itself. Its tone repeats
	// until the notification is seen (Android's "Agent loop needs you" channel; a sticky
	// urgent notification with a repeating sound on Linux).
	KindAttention = "attention"
	// KindClear takes an earlier alert about the same chat down (it was answered or moved on);
	// it is not shown or kept in the history.
	KindClear = "clear"
)

// Alert is one "needs you" or "finished" message from a program on a paired device.
type Alert struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Body   string `json:"body,omitempty"`
	Kind   string `json:"kind,omitempty"`
	Source string `json:"source,omitempty"` // claude, codex, shell, …
	// Where the program runs on the sender, so a tap can open the right terminal.
	Host    string `json:"host,omitempty"`
	Cwd     string `json:"cwd,omitempty"`
	Session string `json:"tmux_session,omitempty"`
	Window  string `json:"tmux_window,omitempty"`
	Pane    string `json:"tmux_pane,omitempty"`
	// Agent names the agent pane on the sender (agentwatch key), so an answer can reach it.
	Agent string `json:"agent,omitempty"`
	// Chat is the agent chat on the sender the alert is about: one notification per chat, and a
	// tap opens it.
	Chat string `json:"chat,omitempty"`
	// Prompt and Options are what the agent shows when it asks to choose (read off the pane).
	Prompt  string   `json:"prompt,omitempty"`
	Options []Option `json:"options,omitempty"`
	// Also names one more device to tell besides the subscribers: the device that started the
	// chat. Only the sender's outbox reads it; it is never sent.
	Also     string `json:"also,omitempty"`
	OnlyAlso bool   `json:"only_also,omitempty"` // skip subscribers for a targeted notification
	// To lists the only devices to tell (an agent chat's own subscribers) when OnlyTo is set,
	// instead of the devices subscribed to all of this device's agents. Sender side only.
	To     []string `json:"to,omitempty"`
	OnlyTo bool     `json:"only_to,omitempty"`
	// Set by the receiver from the authenticated sender.
	From   string `json:"from,omitempty"`
	FromID string `json:"from_id,omitempty"`
	At     int64  `json:"at,omitempty"` // Unix milliseconds
}

// Option is one numbered choice an agent offers, such as "1. Yes".
type Option struct {
	Key   string `json:"key"`
	Label string `json:"label"`
}

// MaxOptions bounds the choices an alert carries.
const MaxOptions = 9

// Clip trims s to n bytes on a rune boundary and replaces control characters (newlines are kept
// when multiline).
func Clip(s string, n int, multiline bool) string { return clip(s, n, multiline) }

func clip(s string, n int, multiline bool) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if r == '\n' && multiline {
			return r
		}
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(s, "")))
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}

var kinds = []string{KindApproval, KindQuestion, KindDone, KindFailed, KindInfo, KindAttention, KindClear}

// Sanitize bounds and cleans every field an alert carries over the network.
func (a Alert) Sanitize() Alert {
	a.ID = strings.ToLower(clip(a.ID, 32, false))
	if _, err := hex.DecodeString(a.ID); err != nil || len(a.ID) != 32 {
		a.ID = NewID()
	}
	a.Title = clip(a.Title, 120, false)
	a.Body = clip(a.Body, 600, true)
	a.Kind = strings.ToLower(clip(a.Kind, 16, false))
	if !slices.Contains(kinds, a.Kind) {
		a.Kind = KindInfo
	}
	a.Source = strings.ToLower(clip(a.Source, 24, false))
	a.Host = clip(a.Host, 64, false)
	a.Cwd = clip(a.Cwd, 256, false)
	a.Session = clip(a.Session, 64, false)
	a.Window = clip(a.Window, 64, false)
	a.Pane = clip(a.Pane, 16, false)
	a.Agent = clip(a.Agent, 48, false)
	a.Chat = clip(a.Chat, 32, false)
	a.Prompt = clip(a.Prompt, 200, false)
	var opts []Option
	for _, o := range a.Options {
		o.Key, o.Label = clip(o.Key, 1, false), clip(o.Label, 80, false)
		if len(opts) < MaxOptions && len(o.Key) == 1 && o.Key[0] >= '1' && o.Key[0] <= '9' && o.Label != "" {
			opts = append(opts, o)
		}
	}
	a.Options = opts
	a.From = clip(a.From, 64, false)
	a.FromID = clip(a.FromID, 128, false)
	a.Also = clip(a.Also, 128, false)
	if len(a.To) > 16 {
		a.To = a.To[:16]
	}
	for i := range a.To {
		a.To[i] = clip(a.To[i], 128, false)
	}
	if a.Title == "" {
		a.Title = "A program needs you"
	}
	return a
}

// NewID returns a random 128-bit alert ID.
func NewID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// Dir holds alert state under the Covey state directory.
func Dir(state string) string { return filepath.Join(state, "alerts") }

// OutboxDir holds alerts waiting for the agent to send them.
func OutboxDir(state string) string { return filepath.Join(Dir(state), "outbox") }

// InboxDir holds received alerts until the app shows them (Android watches it).
func InboxDir(state string) string { return filepath.Join(Dir(state), "inbox") }

func historyPath(state string) string  { return filepath.Join(Dir(state), "received.json") }
func settingsPath(state string) string { return filepath.Join(Dir(state), "settings.json") }

// SentPath records the last delivery result, for `notify status`.
func SentPath(state string) string { return filepath.Join(Dir(state), "last-sent.json") }

// WritePrivate writes data atomically with owner-only permissions.
func WritePrivate(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	_, werr := tmp.Write(data)
	cerr := tmp.Close()
	if werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Chmod(tmp.Name(), 0o600)
	}
	if werr == nil {
		werr = os.Rename(tmp.Name(), path)
	}
	if werr != nil {
		_ = os.Remove(tmp.Name())
	}
	return werr
}

func fileName(a Alert) string {
	return fmt.Sprintf("%019d-%s.json", time.Now().UnixNano(), a.ID)
}

// Queue puts an alert in the outbox for the running agent to send.
func Queue(state string, a Alert) (Alert, error) {
	a.From, a.FromID, a.At = "", "", time.Now().UnixMilli()
	a = a.Sanitize()
	b, err := json.Marshal(a)
	if err != nil {
		return a, err
	}
	return a, WritePrivate(filepath.Join(OutboxDir(state), fileName(a)), b)
}

// Settings are this device's alert preferences.
type Settings struct {
	// Receive shows alerts from paired devices here (default on).
	Receive *bool `json:"receive,omitempty"`
}

// Receives reports whether this device shows alerts from paired devices.
func (s Settings) Receives() bool { return s.Receive == nil || *s.Receive }

func LoadSettings(state string) Settings {
	var s Settings
	if raw, err := os.ReadFile(settingsPath(state)); err == nil {
		_ = json.Unmarshal(raw, &s)
	}
	return s
}

func SaveSettings(state string, s Settings) error {
	b, _ := json.Marshal(s)
	return WritePrivate(settingsPath(state), b)
}

// historyLimit bounds the received-alert list the Home inbox shows.
const historyLimit = 50

// ErrOff means this device does not show alerts from paired devices.
var ErrOff = errors.New("alerts are off on this device")

// Receive stores an alert from a paired device: in the history the app lists and in the
// inbox the Android notifier consumes. A repeated ID is accepted once.
func Receive(state string, a Alert) (bool, error) {
	if !LoadSettings(state).Receives() {
		return false, ErrOff
	}
	if a.Kind == KindClear {
		// Only for the app's notification; nothing to keep.
		one, _ := json.Marshal(a)
		return true, WritePrivate(filepath.Join(InboxDir(state), fileName(a)), one)
	}
	hist := History(state)
	for _, h := range hist {
		if h.ID == a.ID && h.FromID == a.FromID {
			return false, nil
		}
	}
	hist = append([]Alert{a}, hist...)
	if len(hist) > historyLimit {
		hist = hist[:historyLimit]
	}
	b, _ := json.Marshal(hist)
	if err := WritePrivate(historyPath(state), b); err != nil {
		return false, err
	}
	one, _ := json.Marshal(a)
	return true, WritePrivate(filepath.Join(InboxDir(state), fileName(a)), one)
}

// History lists received alerts, newest first.
func History(state string) []Alert {
	var out []Alert
	if raw, err := os.ReadFile(historyPath(state)); err == nil {
		_ = json.Unmarshal(raw, &out)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At > out[j].At })
	return out
}

// Dismiss removes one alert (or all when id is empty) from the history.
func Dismiss(state, id string) error {
	hist := History(state)
	if id == "" {
		hist = nil
	} else {
		hist = slices.DeleteFunc(hist, func(a Alert) bool { return a.ID == id })
	}
	if hist == nil {
		hist = []Alert{}
	}
	b, _ := json.Marshal(hist)
	return WritePrivate(historyPath(state), b)
}
