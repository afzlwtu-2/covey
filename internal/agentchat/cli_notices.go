// User-facing CLI messages share the chat timeline without triggering an attention alert.
package agentchat

import (
	"encoding/json"
	"io"
	"net/url"
	"regexp"
	"strings"
	"unicode"
)

var cliLabel = regexp.MustCompile(`(?i)^(tip|offer|alert|warning|notice|announcement):[ \t]+(.+)$`)
var sensitiveNotice = regexp.MustCompile(`(?i)(bearer\s+|(?:api[_-]?key|password|token|secret|authorization|credential|code)[ \t]*[:=]|://[^/\s]+@)`)

func plainNotice(text string) string {
	text = ansiRE.ReplaceAllString(oscRE.ReplaceAllString(text, ""), "")
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, text))
}

// noteStartupNotice reports whether a static startup promo/tip key has not been shown yet
// during this agent's run, marking it seen so it is not repeated across every new chat.
func (m *Manager) noteStartupNotice(key string) bool {
	if m == nil || key == "" {
		return true
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.seenNotices == nil {
		m.seenNotices = map[string]bool{}
	}
	if m.seenNotices[key] {
		return false
	}
	m.seenNotices[key] = true
	return true
}

// cliNotice is deliberately separate from attention, approvals and assistant replies.
func (s *Session) cliNotice(kind, text, link string) {
	text = plainNotice(text)
	if text == "" || sensitiveNotice.MatchString(text) {
		return
	}
	if m := cliLabel.FindStringSubmatch(text); m != nil {
		kind, text = strings.ToLower(m[1]), m[2]
	}
	switch kind {
	case "alert", "warning", "tip", "offer":
	default:
		kind = "notice"
	}
	if len(text) > 4096 {
		text = strings.ToValidUTF8(text[:4096], "") + "…"
	}
	if u, err := url.Parse(link); err == nil && (u.Scheme == "https" || u.Scheme == "http") &&
		u.Hostname() != "" && u.User == nil && !sensitiveNotice.MatchString(link) &&
		len(link) <= 1024 && !strings.Contains(text, link) {
		text += "\n\n" + u.String()
	}
	s.upsert(Item{ID: "n-" + newID(), Kind: KindNotice, NoticeKind: kind, Text: text})
}

// Only explicit message events qualify. In particular never mine a tool result or a
// model response for a nested "message", and never replay another session's notice.
func (s *Session) cliEvent(method string, raw json.RawMessage) bool {
	kind := strings.TrimPrefix(method, "session/")
	kind = strings.TrimPrefix(kind, "window/")
	kind = strings.TrimPrefix(kind, "client/")
	kind = strings.TrimPrefix(kind, "notifications/")
	switch kind {
	case "notification", "notice", "alert", "tip", "offer", "warning", "announcement", "info", "informational",
		"showMessage", "message", "system_message", "banner", "promo":
	default:
		return false
	}
	var e struct {
		Type                                         json.RawMessage
		Kind, Level, Title, Text, Message, URL, Link string
		Content                                      json.RawMessage
	}
	_ = json.Unmarshal(raw, &e)
	var typeStr string
	if len(e.Type) > 0 {
		var sType string
		var nType int
		if json.Unmarshal(e.Type, &sType) == nil {
			typeStr = strings.ToLower(strings.TrimSpace(sType))
		} else if json.Unmarshal(e.Type, &nType) == nil {
			switch nType {
			case 1:
				typeStr = "alert"
			case 2:
				typeStr = "warning"
			case 3:
				typeStr = "notice"
			case 4:
				return true // LSP log level: ignore noisy diagnostic logs
			}
		}
	}
	switch kind {
	case "promo":
		kind = "offer"
	case "notification", "informational", "notice", "showMessage", "message", "system_message", "banner":
		kind = firstNonEmpty(strings.ToLower(e.Kind), strings.ToLower(e.Level), typeStr, "notice")
	}
	if kind == "debug" || kind == "trace" || kind == "log" {
		return true
	}
	text := firstNonEmpty(e.Text, e.Message)
	if text == "" && len(e.Content) > 0 {
		var block struct{ Type, Text string }
		if json.Unmarshal(e.Content, &text) != nil && json.Unmarshal(e.Content, &block) == nil && block.Type == "text" {
			text = block.Text
		}
	}
	if e.Title != "" && e.Title != text {
		text = strings.TrimSpace(e.Title + "\n" + text)
	}
	s.cliNotice(kind, text, firstNonEmpty(e.URL, e.Link))
	return true
}

// CLI adapters sometimes write a labelled line outside their protocol. Keep the
// diagnostic tail private and forward only complete, bounded user messages.
type cliLines struct {
	s        *Session
	line     []byte
	overflow bool
}

func (s *Session) cliStderr(tail *tailBuffer) io.Writer {
	return io.MultiWriter(tail, &cliLines{s: s})
}

func (w *cliLines) Write(p []byte) (int, error) {
	for _, b := range p {
		switch {
		case b == '\n':
			if !w.overflow {
				if match := cliLabel.FindStringSubmatch(plainNotice(string(w.line))); match != nil {
					w.s.cliNotice(strings.ToLower(match[1]), match[2], "")
				}
			}
			w.line, w.overflow = w.line[:0], false
		case len(w.line) >= 2048:
			w.overflow = true
		default:
			w.line = append(w.line, b)
		}
	}
	return len(p), nil
}
