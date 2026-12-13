// Tests the Gemini transcription request (key header, audio inline, Roman Urdu prompt) and its errors against a local fake server.
package transcribe

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTranscribeSendsAudioAndReturnsText(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("COVEY_GEMINI_API_KEY", "k-test")
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-goog-api-key") != "k-test" || !strings.HasSuffix(r.URL.Path, "/gemini-flash-lite-latest:generateContent") {
			http.Error(w, "bad", 400)
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":" \"tests chala ke batao\"\n"}]}}]}`))
	}))
	defer srv.Close()
	old := Endpoint
	Endpoint = srv.URL + "/"
	defer func() { Endpoint = old }()

	text, err := Transcribe(context.Background(), Request{Audio: []byte("aac"), MIME: "audio/aac", Language: "roman"})
	if err != nil || text != "tests chala ke batao" {
		t.Fatalf("text %q err %v", text, err)
	}
	parts := got["contents"].([]any)[0].(map[string]any)["parts"].([]any)
	if !strings.Contains(parts[0].(map[string]any)["text"].(string), "Roman Urdu") {
		t.Fatal("prompt does not ask for Roman Urdu")
	}
	inline := parts[1].(map[string]any)["inline_data"].(map[string]any)
	if inline["mime_type"] != "audio/aac" || inline["data"] != base64.StdEncoding.EncodeToString([]byte("aac")) {
		t.Fatalf("audio not inline: %v", inline)
	}
}

func TestTranscribeErrors(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("COVEY_GEMINI_API_KEY", "")
	t.Setenv("GEMINI_API_KEY", "")
	oldAgy := agyPath
	agyPath = func() string { return "" }
	defer func() { agyPath = oldAgy }()
	if _, err := Transcribe(context.Background(), Request{Audio: []byte("x")}); !errors.Is(err, ErrNoKey) {
		t.Fatalf("want ErrNoKey, got %v", err)
	}
	t.Setenv("COVEY_GEMINI_API_KEY", "k")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(403)
		_, _ = w.Write([]byte(`{"error":{"status":"PERMISSION_DENIED","message":"key invalid"}}`))
	}))
	defer srv.Close()
	old := Endpoint
	Endpoint = srv.URL + "/"
	defer func() { Endpoint = old }()
	if _, err := Transcribe(context.Background(), Request{Audio: []byte("x")}); err == nil || !strings.Contains(err.Error(), "key invalid") {
		t.Fatalf("want the service's message, got %v", err)
	}
	if _, err := Transcribe(context.Background(), Request{}); err == nil {
		t.Fatal("empty audio accepted")
	}
}

// Without a key, a signed-in agy writes the message down from a scratch folder with the file.
func TestTranscribeFallsBackToAgy(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("COVEY_GEMINI_API_KEY", "")
	t.Setenv("GEMINI_API_KEY", "")
	fake := filepath.Join(t.TempDir(), "agy")
	// Fails unless the recording is in its working folder, then prints a quoted transcript.
	script := "#!/bin/sh\n[ -f voice-message.aac ] || { echo missing >&2; exit 3; }\n" +
		"echo '\"theek hai, commit kar do\"'\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	old := agyPath
	agyPath = func() string { return fake }
	defer func() { agyPath = old }()
	if !Available() {
		t.Fatal("agy should make transcription available")
	}
	text, err := Transcribe(context.Background(), Request{Audio: []byte("aac"), MIME: "audio/aac", Language: "roman"})
	if err != nil || text != "theek hai, commit kar do" {
		t.Fatalf("text %q err %v", text, err)
	}
}
