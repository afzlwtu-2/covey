// Tests for chat attachments: stored names, refused paths, image blocks per agent, the HTTP routes and the @ file search.
package agentchat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A 1×1 PNG.
var tinyPNG = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00\x1f\x15\xc4\x89" +
	"\x00\x00\x00\rIDATx\x9cc\xf8\x0f\x00\x00\x01\x01\x00\x05\x18\xd8N\x00\x00\x00\x00IEND\xaeB`\x82")

func attachChat(t *testing.T) (*Manager, *Session) {
	t.Helper()
	m, _ := newTestManager(t)
	info, err := m.Create(CreateRequest{Provider: "fake-acp", Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	s, err := m.Get(info.ID)
	if err != nil {
		t.Fatal(err)
	}
	return m, s
}

func TestAttachKeepsFilesInTheChatAndNeverReplaces(t *testing.T) {
	m, s := attachChat(t)
	a, err := m.Attach(s.Info().ID, "../../evil\x00 name.png", bytes.NewReader(tinyPNG))
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(a.Path) != s.attachDir() || !a.Image || a.Mime != "image/png" || a.Size != int64(len(tinyPNG)) {
		t.Fatalf("attachment: %+v", a)
	}
	if a.Name != "evil name.png" {
		t.Fatalf("name %q", a.Name)
	}
	b, err := m.Attach(s.Info().ID, "evil name.png", strings.NewReader("hello"))
	if err != nil {
		t.Fatal(err)
	}
	if b.Path == a.Path || b.Image || !strings.HasPrefix(b.Mime, "text/plain") {
		t.Fatalf("second attachment: %+v", b)
	}
	if got, _ := os.ReadFile(a.Path); !bytes.Equal(got, tinyPNG) {
		t.Fatal("the first file changed")
	}
	if st, _ := os.Stat(a.Path); st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode())
	}
	if n := attachName(strings.Repeat("x", 300) + ".tar.gz"); len(n) != 100 || !strings.HasSuffix(n, ".gz") {
		t.Fatalf("long name %q", n)
	}
}

func TestPromptFilesRefusesFilesOutsideTheChat(t *testing.T) {
	m, s := attachChat(t)
	id := s.Info().ID
	outside := filepath.Join(t.TempDir(), "secret.txt")
	_ = os.WriteFile(outside, []byte("x"), 0o600)
	a, err := m.Attach(id, "ok.txt", strings.NewReader("ok"))
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(s.attachDir(), "link.txt")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{outside, filepath.Join(s.attachDir(), "..", "info.json"), s.attachDir(), link,
		filepath.Join(s.attachDir(), "gone.txt"), "relative.txt"} {
		if err := m.PromptFiles(id, "look", []string{a.Path, p}, false); !errors.Is(err, ErrBadRequest) {
			t.Fatalf("%s: %v", p, err)
		}
	}
	if err := m.PromptFiles(id, "", []string{a.Path}, false); err != nil {
		t.Fatal(err)
	}
	_, items := waitFor(t, m, id, "the message with its file", func(i Info, items []Item) bool {
		for _, it := range items {
			if it.Kind == KindUser && len(it.Files) == 1 {
				return true
			}
		}
		return false
	})
	for _, it := range items {
		if it.Kind == KindUser && (it.Text != "" || it.Files[0].Path != a.Path || it.Files[0].Name != "ok.txt") {
			t.Fatalf("user item: %+v", it)
		}
	}
	if got := s.Info().Title; got != "ok.txt" {
		t.Fatalf("title %q", got)
	}
}

func TestAttachedImagesGoToEachAgent(t *testing.T) {
	m := &Manager{pending: map[*Session]bool{}, saveWake: make(chan struct{}, 1)}
	s := newSession(m, Info{ID: "x", Usage: &Usage{}})
	s.dir = t.TempDir()
	_ = os.MkdirAll(s.attachDir(), 0o700)
	img := filepath.Join(s.attachDir(), "abcd1234-shot.png")
	doc := filepath.Join(s.attachDir(), "abcd1235-notes.md")
	_ = os.WriteFile(img, tinyPNG, 0o600)
	_ = os.WriteFile(doc, []byte("# notes"), 0o600)
	files := []Attachment{{Path: img}, {Path: doc}}
	text := attachedText("what is this?", files)
	if !strings.Contains(text, "[Attached file: "+img+"]\n[Attached file: "+doc+"]") || !strings.HasPrefix(text, "what is this?\n\n") {
		t.Fatalf("text %q", text)
	}

	// Claude: an image block in the user message.
	sent := sentLines{ch: make(chan string, 1)}
	cd := &claudeDriver{m: m, s: s, stdin: sent}
	if err := cd.prompt(context.Background(), text); err != nil {
		t.Fatal(err)
	}
	var msg struct {
		Message struct {
			Content []struct {
				Type   string
				Text   string
				Source struct {
					Type      string
					MediaType string `json:"media_type"`
					Data      string
				}
			}
		}
	}
	if err := json.Unmarshal([]byte(<-sent.ch), &msg); err != nil {
		t.Fatal(err)
	}
	c := msg.Message.Content
	if len(c) != 2 || c[0].Text != text || c[1].Type != "image" || c[1].Source.MediaType != "image/png" || c[1].Source.Data == "" {
		t.Fatalf("claude content: %+v", c)
	}

	// Codex: a localImage, unless the model does not see images.
	s.update(func(i *Info) {
		i.Images, i.Model = true, "gpt-x"
		i.Models = []Option{{ID: "gpt-x"}, {ID: "gpt-text", NoImages: true}}
	})
	xd := &codexDriver{m: m, s: s}
	if in := xd.input(text); len(in) != 2 || in[1]["type"] != "localImage" || in[1]["path"] != img {
		t.Fatalf("codex input: %v", in)
	}
	s.update(func(i *Info) { i.Model = "gpt-text" })
	if in := xd.input(text); len(in) != 1 {
		t.Fatalf("codex input for a text-only model: %v", in)
	}

	// ACP: an image block only when the agent said it takes images.
	ad := &acpDriver{m: m, s: s}
	s.update(func(i *Info) { i.Model, i.Models = "", nil })
	if b := ad.content(text); len(b) != 2 || b[1]["type"] != "image" || b[1]["mimeType"] != "image/png" {
		t.Fatalf("acp content: %v", b)
	}
	s.update(func(i *Info) { i.Images = false })
	if b := ad.content(text); len(b) != 1 {
		t.Fatalf("acp content without image support: %v", b)
	}

	// A line naming a file outside the chat is only text.
	outside := filepath.Join(t.TempDir(), "x.png")
	_ = os.WriteFile(outside, tinyPNG, 0o600)
	if got := s.attachedImages("[Attached file: " + outside + "]"); len(got) != 0 {
		t.Fatalf("outside image inlined: %v", got)
	}
}

func TestAttachmentRoutes(t *testing.T) {
	m, s := attachChat(t)
	id := s.Info().ID
	h := m.Handler()
	r := httptest.NewRequest(http.MethodPost, Prefix+"/sessions/"+id+"/attachments?name=shot.png", bytes.NewReader(tinyPNG))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var a Attachment
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &a) != nil || !a.Image {
		t.Fatalf("upload: %d %s", w.Code, w.Body)
	}
	r = httptest.NewRequest(http.MethodGet, Prefix+"/sessions/"+id+"/attachments?path="+url.QueryEscape(a.Path), nil)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), tinyPNG) || w.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("download: %d %q", w.Code, w.Header())
	}
	r = httptest.NewRequest(http.MethodGet, Prefix+"/sessions/"+id+"/attachments?path="+url.QueryEscape(filepath.Join(s.dir, "info.json")), nil)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("the chat's own files were served: %d", w.Code)
	}
	body, _ := json.Marshal(map[string]any{"text": "see", "files": []string{a.Path}})
	r = httptest.NewRequest(http.MethodPost, Prefix+"/sessions/"+id+"/prompt", bytes.NewReader(body))
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("prompt: %d %s", w.Code, w.Body)
	}
}

func TestFilesSuggestsPathsInTheChatFolder(t *testing.T) {
	m, s := attachChat(t)
	root := s.Info().Cwd
	for _, p := range []string{"README.md", "app/lib/features/chat/chat_thread.dart", "app/lib/main.dart",
		"node_modules/x/chat.js", ".git/chat", "internal/agentchat/chat.go", ".hidden/chat.txt"} {
		full := filepath.Join(root, p)
		_ = os.MkdirAll(filepath.Dir(full), 0o700)
		_ = os.WriteFile(full, nil, 0o600)
	}
	got, err := m.Files(s.Info().ID, "chat")
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, f := range got {
		paths = append(paths, f.Path)
	}
	joined := strings.Join(paths, " ")
	if len(paths) == 0 || paths[0] != "app/lib/features/chat/" && paths[0] != "internal/agentchat/chat.go" {
		t.Fatalf("best match first: %v", paths)
	}
	for _, skip := range []string{"node_modules", ".git/", ".hidden"} {
		if strings.Contains(joined, skip) {
			t.Fatalf("%s listed: %v", skip, paths)
		}
	}
	if !strings.Contains(joined, "chat_thread.dart") {
		t.Fatalf("missing chat_thread.dart: %v", paths)
	}
	top, _ := m.Files(s.Info().ID, "")
	for _, f := range top {
		if strings.Contains(strings.TrimSuffix(f.Path, "/"), "/") {
			t.Fatalf("an empty query lists only the top folder: %v", top)
		}
	}
	if got, _ := m.Files(s.Info().ID, "ctd"); len(got) == 0 || got[0].Path != "app/lib/features/chat/chat_thread.dart" {
		t.Fatalf("letters in order: %v", got)
	}
}
