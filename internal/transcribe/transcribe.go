// Package transcribe turns a recorded voice message into text with Gemini (the owner's API key on this device, about 2 s) or, without a key, the signed-in Antigravity CLI (agy, about 20–30 s), writing Urdu and Urdu–English speech as Roman Urdu the way Pakistanis type it.
package transcribe

import (
	"bytes"
	"context"
	gwsocket "covey/internal/netgw/socket"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// ErrNoKey means this device can transcribe neither with a Gemini API key nor with agy.
var ErrNoKey = errors.New("no Gemini API key or signed-in agy on this device: store the key as gemini/api-key in the Agent Hub and unlock it (or set GEMINI_API_KEY), or sign in to agy")

// MaxAudio is the largest recording accepted (about four minutes of Covey's 32 kb/s AAC).
const MaxAudio = 1 << 20

// Endpoint and Model can be changed by tests and by COVEY_TRANSCRIBE_MODEL.
var (
	Endpoint = "https://generativelanguage.googleapis.com/v1beta/models/"
	Model    = "gemini-flash-lite-latest" // about 3 s for a short message; Flash took 8–40 s
	client   = gwsocket.HTTPClient(60 * time.Second)
)

// Request is one recording: its bytes, MIME type (audio/aac, audio/wav…) and the language the
// speaker chose: "roman" (Roman Urdu, the default) or "en".
type Request struct {
	Audio    []byte
	MIME     string
	Language string
	// Key is a Gemini API key the caller found (the Agent Hub's gemini/api-key); empty uses Key().
	Key string
}

// Key is the Gemini API key from the environment (COVEY_GEMINI_API_KEY, GEMINI_API_KEY) or,
// on a device whose credentials are not in the Agent Hub yet, the plaintext file. Empty when
// there is none.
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
func Available() bool { return Key() != "" || agyPath() != "" }

// agyPath finds the Antigravity CLI; tests replace it.
var agyPath = func() string {
	if p, err := exec.LookPath("agy"); err == nil {
		return p
	}
	if home, err := os.UserHomeDir(); err == nil {
		for _, p := range []string{".local/bin/agy", ".antigravity/bin/agy"} {
			if st, err := os.Stat(filepath.Join(home, p)); err == nil && !st.IsDir() {
				return filepath.Join(home, p)
			}
		}
	}
	return ""
}

// viaAgy asks the signed-in Antigravity CLI to transcribe: a whole agent turn, so slower, on
// the owner's agy plan. It runs in an empty scratch folder holding only the recording.
func viaAgy(ctx context.Context, agy string, r Request) (string, error) {
	dir, err := os.MkdirTemp("", "covey-voice-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	ext := map[string]string{"audio/wav": ".wav", "audio/x-wav": ".wav", "audio/mpeg": ".mp3", "audio/ogg": ".ogg", "audio/flac": ".flac"}[r.MIME]
	if ext == "" {
		ext = ".aac"
	}
	name := "voice-message" + ext
	if err := os.WriteFile(filepath.Join(dir, name), r.Audio, 0o600); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 150*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, agy, "-p",
		"The audio file "+name+" in this folder is a voice message. "+prompt(r.Language)+
			" Do not run commands or change files.",
		"--print-timeout", "140s")
	cmd.Dir = dir
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errOut.String())
		if len(msg) > 300 {
			msg = msg[:300]
		}
		return "", fmt.Errorf("agy could not transcribe: %v %s", err, msg)
	}
	return strings.Trim(strings.TrimSpace(out.String()), "\"“”"), nil
}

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
	if len(r.Audio) == 0 {
		return "", errors.New("empty recording")
	}
	if len(r.Audio) > MaxAudio {
		return "", fmt.Errorf("recording too long (%d bytes)", len(r.Audio))
	}
	key := r.Key
	if key == "" {
		key = Key()
	}
	if key == "" {
		if agy := agyPath(); agy != "" {
			return viaAgy(ctx, agy, r)
		}
		return "", ErrNoKey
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
