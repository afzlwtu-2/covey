package push

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const goodToken = "dA1b2C3d4E5f6G7h8I9j0:APA91bExampleToken_-x"

type fakeGoogle struct {
	key        *rsa.PublicKey
	tokens     atomic.Int32
	sends      atomic.Int32
	lastBody   atomic.Value
	sendStatus int
	sendBody   string
}

func (g *fakeGoogle) handler(t *testing.T) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		parts := strings.Split(r.PostForm.Get("assertion"), ".")
		if len(parts) != 3 || r.PostForm.Get("grant_type") != "urn:ietf:params:oauth:grant-type:jwt-bearer" {
			http.Error(w, "bad", 400)
			return
		}
		sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
		sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
		if rsa.VerifyPKCS1v15(g.key, crypto.SHA256, sum[:], sig) != nil {
			http.Error(w, "signature", 401)
			return
		}
		claims, _ := base64.RawURLEncoding.DecodeString(parts[1])
		var c map[string]any
		_ = json.Unmarshal(claims, &c)
		if c["scope"] != messagingScope || c["iss"] != "sender@example.iam.gserviceaccount.com" {
			t.Errorf("claims %v", c)
		}
		g.tokens.Add(1)
		_, _ = w.Write([]byte(`{"access_token":"ya29.test","expires_in":3600}`))
	})
	mux.HandleFunc("POST /v1/projects/proj/messages:send", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ya29.test" {
			http.Error(w, "auth", 401)
			return
		}
		b, _ := io.ReadAll(r.Body)
		g.lastBody.Store(b)
		g.sends.Add(1)
		if g.sendStatus != 0 {
			w.WriteHeader(g.sendStatus)
			_, _ = w.Write([]byte(g.sendBody))
			return
		}
		_, _ = w.Write([]byte(`{"name":"projects/proj/messages/1"}`))
	})
	return mux
}

func newSender(t *testing.T, g *fakeGoogle) (*FCM, *httptest.Server) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	g.key = &key.PublicKey
	srv := httptest.NewServer(g.handler(t))
	t.Cleanup(srv.Close)
	der, _ := x509.MarshalPKCS8PrivateKey(key)
	pemKey := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	f, err := New(ServiceAccount{ProjectID: "proj", ClientEmail: "sender@example.iam.gserviceaccount.com", PrivateKey: pemKey, TokenURI: srv.URL + "/token"})
	if err != nil {
		t.Fatal(err)
	}
	f.Endpoint = srv.URL
	return f, srv
}

func TestSendSignsJWTCachesTokenAndSendsHighPriority(t *testing.T) {
	g := &fakeGoogle{}
	f, _ := newSender(t, g)
	for range 2 {
		if err := f.Send(context.Background(), goodToken, map[string]string{"w": "1"}, WakeTTL); err != nil {
			t.Fatal(err)
		}
	}
	if g.tokens.Load() != 1 || g.sends.Load() != 2 {
		t.Fatalf("oauth %d sends %d; want 1 and 2", g.tokens.Load(), g.sends.Load())
	}
	var body struct {
		Message struct {
			Token   string                         `json:"token"`
			Data    map[string]string              `json:"data"`
			Android struct{ Priority, TTL string } `json:"android"`
		} `json:"message"`
	}
	_ = json.Unmarshal(g.lastBody.Load().([]byte), &body)
	if body.Message.Token != goodToken || body.Message.Data["w"] != "1" || body.Message.Android.Priority != "HIGH" || body.Message.Android.TTL != "60s" {
		t.Fatalf("message %+v", body.Message)
	}
}

func TestUnregisteredTokenIsReported(t *testing.T) {
	g := &fakeGoogle{sendStatus: 404, sendBody: `{"error":{"status":"NOT_FOUND","details":[{"errorCode":"UNREGISTERED"}]}}`}
	f, _ := newSender(t, g)
	if err := f.Send(context.Background(), goodToken, nil, WakeTTL); err != ErrUnregistered {
		t.Fatalf("got %v", err)
	}
	g2 := &fakeGoogle{sendStatus: 503, sendBody: `{}`}
	f2, _ := newSender(t, g2)
	if err := f2.Send(context.Background(), goodToken, nil, WakeTTL); err == nil || err == ErrUnregistered {
		t.Fatalf("got %v", err)
	}
}

type recordSender struct {
	err  error
	got  []string
	data []map[string]string
}

func (r *recordSender) Send(_ context.Context, token string, data map[string]string, _ time.Duration) error {
	r.got = append(r.got, token)
	r.data = append(r.data, data)
	return r.err
}

func TestGatewayValidatesAndMapsErrors(t *testing.T) {
	rec := &recordSender{}
	srv := httptest.NewServer(Handler(rec))
	defer srv.Close()
	post := func(body string) int {
		resp, err := http.Post(srv.URL+"/v1/send", "application/json", bytes.NewBufferString(body))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if c := post(`{"token":"` + goodToken + `","data":{"w":"1","n":"abc123"}}`); c != 200 {
		t.Fatalf("good send %d", c)
	}
	for _, bad := range []string{
		`{"token":"short","data":{}}`,
		`{"token":"` + goodToken + `","data":{"w":"hello world"}}`,
		`{"token":"` + goodToken + `","data":{"Title":"x"}}`,
		`not json`,
	} {
		if c := post(bad); c != 400 {
			t.Fatalf("%s → %d", bad, c)
		}
	}
	rec.err = ErrUnregistered
	if c := post(`{"token":"` + goodToken + `","data":{}}`); c != http.StatusGone {
		t.Fatalf("unregistered → %d", c)
	}
	if len(rec.got) != 2 {
		t.Fatalf("sent %d", len(rec.got))
	}
}

func TestListenOnlyLoopbackAndKeyFileMode(t *testing.T) {
	if _, err := Listen("0.0.0.0:0"); err == nil {
		t.Fatal("non-loopback listen accepted")
	}
	ln, err := Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ln.Close()
	path := filepath.Join(t.TempDir(), "sa.json")
	_ = os.WriteFile(path, []byte(`{}`), 0o644)
	if _, err := LoadServiceAccount(path); err == nil || !strings.Contains(err.Error(), "chmod 600") {
		t.Fatalf("world-readable key: %v", err)
	}
}
