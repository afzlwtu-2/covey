// Package ring lets a paired device ring, notify or vibrate this one (to find it, or to get attention): the request format and the private inbox the app plays from.
package ring

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"covey/internal/alerts"
)

// Path is the mTLS route that receives a ring request from a paired device.
const Path = "/v1/ring"

// Feature is advertised in /v1/device by agents that accept ring requests.
const Feature = "device-ring-v1"

// ACLResource is the access a sender needs. A ring carries at most a short message, so it
// follows the device's "Send text" permission, like agent alerts.
const ACLResource = alerts.ACLResource

// Modes a sender can ask for.
const (
	// ModeRing plays the alarm sound at full alarm volume (even in silent mode) and vibrates
	// until someone stops it or a minute passes: for finding a lost device.
	ModeRing = "ring"
	// ModeNotify posts a notification with the device's normal notification sound.
	ModeNotify = "notify"
	// ModeVibrate vibrates for a few seconds and posts a silent notification.
	ModeVibrate = "vibrate"
	// ModeStop silences a ring this sender started.
	ModeStop = "stop"
	// ModeSpeak reads the message aloud (an agent's short summary) where the owner turned
	// Read aloud on, and posts a quiet notification otherwise.
	ModeSpeak = "speak"
)

// MaxMessage bounds the optional message, in bytes.
const MaxMessage = 300

// MaxSpeak bounds a message read aloud: a summary of a few sentences.
const MaxSpeak = 900

// ErrMode is returned for an unknown mode.
var ErrMode = errors.New("mode must be ring, notify, vibrate, speak or stop")

// Request is what the sender posts.
type Request struct {
	Mode    string `json:"mode"`
	Message string `json:"message,omitempty"`
}

// Event is one request as the receiver stores it for the app; From and FromID come from the
// authenticated sender, never from the request.
type Event struct {
	ID      string `json:"id"`
	Mode    string `json:"mode"`
	Message string `json:"message,omitempty"`
	From    string `json:"from,omitempty"`
	FromID  string `json:"from_id"`
	At      int64  `json:"at"` // Unix milliseconds
}

// ValidMode reports whether m is a mode a sender may ask for.
func ValidMode(m string) bool {
	switch m {
	case ModeRing, ModeNotify, ModeVibrate, ModeStop, ModeSpeak:
		return true
	}
	return false
}

// Normalize checks the mode and cleans the message.
func (r Request) Normalize() (Request, error) {
	r.Mode = strings.ToLower(strings.TrimSpace(r.Mode))
	if r.Mode == "" {
		r.Mode = ModeRing
	}
	if !ValidMode(r.Mode) {
		return r, ErrMode
	}
	limit := MaxMessage
	if r.Mode == ModeSpeak {
		limit = MaxSpeak
		if strings.TrimSpace(r.Message) == "" {
			return r, errors.New("speak needs a message")
		}
	}
	r.Message = alerts.Clip(r.Message, limit, true)
	if r.Mode == ModeStop {
		r.Message = ""
	}
	return r, nil
}

// InboxDir holds ring requests until the app plays them (Android watches it).
func InboxDir(state string) string { return filepath.Join(state, "ring", "inbox") }

// Receive stores an event for the app. Each event is its own file, named so a directory
// listing is in arrival order.
func Receive(state string, e Event) (Event, error) {
	if e.ID == "" {
		var b [8]byte
		_, _ = rand.Read(b[:])
		e.ID = hex.EncodeToString(b[:])
	}
	if e.At == 0 {
		e.At = time.Now().UnixMilli()
	}
	if err := os.MkdirAll(InboxDir(state), 0o700); err != nil {
		return e, err
	}
	raw, err := json.Marshal(e)
	if err != nil {
		return e, err
	}
	name := fmt.Sprintf("%013d-%s.json", e.At, e.ID)
	return e, alerts.WritePrivate(filepath.Join(InboxDir(state), name), raw)
}
