// Package transcribe turns a recorded voice message into text with Gemini (the owner's own API key on this device), writing Urdu and Urdu–English speech as Roman Urdu the way Pakistanis type it.
package transcribe

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ErrNoKey means this device has no Gemini API key for transcription.
var ErrNoKey = errors.New("no Gemini API key on this device: put it in ~/.config/agent-secrets/gemini/api-key or GEMINI_API_KEY")

// MaxAudio is the largest recording accepted (about four minutes of Covey's 32 kb/s AAC).
const MaxAudio = 1 << 20

// Endpoint and Model can be changed by tests and by COVEY_TRANSCRIBE_MODEL.
var (
	Endpoint = "https://generativelanguage.googleapis.com/v1beta/models/"
	Model    = "gemini-flash-latest"
	client   = &http.Client{Timeout: 60 * time.Second}
)

// Request is one recording: its bytes, MIME type (audio/aac, audio/wav…) and the language the
// speaker chose: "roman" (Roman Urdu, the default) or "en".
type Request struct {
	Audio    []byte
	MIME     string
	Language string
}

// Key is the Gemini API key: COVEY_GEMINI_API_KEY, GEMINI_API_KEY, then the owner's
// plaintext store file. Empty when there is none.
func Key() string {
	for _, env := range []string{"COVEY_GEMINI_API_KEY", "GEMINI_API_KEY"} {
		if v := strings.TrimSpace(os.Getenv(env)); v != "" {
			return v
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	for _, d := range []string{".config/agent-secrets", ".config/agents-secrets"} {
		if b, err := os.ReadFile(filepath.Join(home, d, "gemini", "api-key")); err == nil {
			if v := strings.TrimSpace(string(b)); v != "" {
				return v
			}
		}
	}
	return ""
}

// Available reports whether this device can transcribe.
func Available() bool { return Key() != "" }

func prompt(language string) string {
	if language == "en" {
		return "Transcribe this voice message exactly, in English. The speaker is a software developer " +
			"talking to a coding agent: keep technical words, commands, file and product names as they are " +
			"usually written. Output only the transcript, no quotes or notes. If nothing is said, output nothing."
	}
	return "Transcribe this voice message. The speaker is from Pakistan and speaks Urdu, English or a mix of " +
		"both to a coding agent. Write Urdu in Roman Urdu the way Pakistanis type it in chat (for example: " +
		"\"yeh test chala ke batao kya hua\", \"theek hai\", \"nahi\", \"kya\", \"mujhe\", \"kar do\"), " +
		"never in Urdu or Hindi script. Keep English words, technical terms, commands, file and product names " +
		"in English as usually written. Write numbers as digits. Output only the transcript, no quotes, " +
		"translation or notes. If nothing is said, output nothing."
}

// Transcribe sends the recording to Gemini and returns the text.
func Transcribe(ctx context.Context, r Request) (string, error) {
	key := Key()
	if key == "" {
		return "", ErrNoKey
	}
	if len(r.Audio) == 0 {
		return "", errors.New("empty recording")
	}
	if len(r.Audio) > MaxAudio {
		return "", fmt.Errorf("recording too long (%d bytes)", len(r.Audio))
	}
	mime := r.MIME
	if mime == "" {
		mime = "audio/aac"
	}
	model := Model
	if v := strings.TrimSpace(os.Getenv("COVEY_TRANSCRIBE_MODEL")); v != "" {
		model = v
	}
	body, _ := json.Marshal(map[string]any{
		"contents": []any{map[string]any{"parts": []any{
			map[string]any{"text": prompt(r.Language)},
			map[string]any{"inline_data": map[string]string{
				"mime_type": mime,
				"data":      base64.StdEncoding.EncodeToString(r.Audio),
			}},
		}}},
		"generationConfig": map[string]any{"temperature": 0},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, Endpoint+model+":generateContent", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", key)
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("transcription service unreachable: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var out struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
		Error *struct {
			Status  string `json:"status"`
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal(raw, &out)
	if resp.StatusCode != http.StatusOK {
		if out.Error != nil {
			return "", fmt.Errorf("transcription failed: %s: %s", out.Error.Status, out.Error.Message)
		}
		return "", fmt.Errorf("transcription failed: HTTP %d", resp.StatusCode)
	}
	var text strings.Builder
	for _, c := range out.Candidates {
		for _, p := range c.Content.Parts {
			text.WriteString(p.Text)
		}
		break
	}
	return strings.Trim(strings.TrimSpace(text.String()), "\"“”"), nil
}
