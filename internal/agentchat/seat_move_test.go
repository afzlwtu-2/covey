// Tests for moving seats between devices: a move that completes, is refused, is interrupted and retried or cancelled; a borrower keeping a seat or handing it to a third device; and a server agent lending every seat it keeps.
package agentchat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

type statusErr struct {
	code    int
	apiCode string
	msg     string
}

func (e statusErr) Error() string   { return e.msg }
func (e statusErr) HTTPStatus() int { return e.code }
func (e statusErr) APICode() string { return e.apiCode }

// seatPeers routes a device's peer requests to the other test managers by device ID, with
// their HTTP status, the way the agent's peer client reports a refusal.
func seatPeers(from string, peers map[string]*Manager, down *bool) func(context.Context, string, string, string, any, any) error {
	return func(_ context.Context, peer, method, path string, in, out any) error {
		if down != nil && *down {
			return errors.New("cannot reach the device: timeout")
		}
		to := peers[peer]
		if to == nil {
			return errors.New("cannot reach the device: unknown")
		}
		b, _ := json.Marshal(in)
		req := httptest.NewRequest(method, path, bytes.NewReader(b))
		req.Header.Set(PeerHeader, from)
		rec := httptest.NewRecorder()
		to.Handler().ServeHTTP(rec, req)
		if rec.Code >= 300 {
			var e struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			}
			_ = json.Unmarshal(rec.Body.Bytes(), &e)
			return statusErr{code: rec.Code, apiCode: e.Code, msg: e.Message}
		}
		return json.Unmarshal(rec.Body.Bytes(), out)
	}
}

func TestMoveSeatToAnotherDevice(t *testing.T) {
	ctx := context.Background()
	laptop, _ := newTestManager(t)
	dubai, _ := newTestManager(t)
	down := false
	laptop.PeerJSON = seatPeers("laptop", map[string]*Manager{"dubai": dubai}, &down)
	cred := filepath.Join(laptop.signinDir("claude", "ch-2"), ".credentials.json")
	writeFile(t, cred, `{"claudeAiOauth":{"accessToken":"a","refreshToken":"r"}}`)
	if err := laptop.setSeat("claude", "ch-2", seatMeta{Account: "ch"}); err != nil {
		t.Fatal(err)
	}
	id := laptop.seatMetas()["claude/ch-2"].ID

	// The receiver is unreachable: the seat stays parked here (unusable) and waits.
	down = true
	if _, err := laptop.MoveSeat(ctx, "claude", "ch-2", "dubai"); err == nil {
		t.Fatal("a move to an unreachable device reported success")
	}
	if fileExists(cred) || !laptop.isCoveySignin("claude", "ch-2") {
		t.Fatal("the seat must be parked, and still listed, while it moves")
	}
	if _, err := laptop.signinEnv("claude", "ch-2"); err == nil {
		t.Fatal("a parked seat could still run")
	}
	// The retry completes it once the receiver answers.
	down = false
	laptop.retryMoves(ctx)
	if laptop.isCoveySignin("claude", "ch-2") || len(laptop.pendingMoves()) != 0 {
		t.Fatal("the giver kept the moved seat")
	}
	offers := func(m *Manager, name string) bool {
		return slices.ContainsFunc(m.Lendables(), func(l Lendable) bool { return l.Provider == "claude" && l.Name == name })
	}
	if offers(laptop, "ch-2") {
		t.Fatal("the giver still offers the moved seat")
	}
	if got := readFile(t, filepath.Join(dubai.signinDir("claude", "ch-2"), ".credentials.json")); got != `{"claudeAiOauth":{"accessToken":"a","refreshToken":"r"}}` {
		t.Fatalf("received credentials: %s", got)
	}
	meta := dubai.seatMetas()["claude/ch-2"]
	if meta.Account != "ch" || meta.ID != id || !offers(dubai, "ch-2") {
		t.Fatalf("received seat: %+v lendable %v", meta, dubai.Lendables())
	}
}

func TestMoveSeatRefusedOrCancelledStaysHere(t *testing.T) {
	ctx := context.Background()
	laptop, _ := newTestManager(t)
	poco, _ := newTestManager(t)
	down := false
	laptop.PeerJSON = seatPeers("laptop", map[string]*Manager{"poco": poco}, &down)
	cred := filepath.Join(laptop.signinDir("codex", "work"), "auth.json")
	body := `{"tokens":{"access_token":"x"}}`
	writeFile(t, cred, body)

	// An unreachable receiver: the seat waits, parked.
	if _, err := laptop.MoveSeat(ctx, "codex", "work", "nobody"); err == nil || fileExists(cred) {
		t.Fatalf("a move to an unreachable device must park the seat: %v", err)
	}
	if _, err := laptop.MoveSeat(ctx, "codex", "work", "poco"); !errors.Is(err, ErrBusy) {
		t.Fatalf("a second move of a moving seat: %v", err)
	}
	laptop.retryMoves(ctx) // the unreachable "nobody" stays pending
	if err := laptop.CancelMove(ctx, "codex", "work"); err == nil {
		t.Fatal("cancel without reaching the receiver must keep waiting")
	}
	// Point the pending move at poco, which never got it: cancel brings the seat back.
	all := laptop.pendingMoves()
	p := all["codex/work"]
	p.To = "poco"
	if err := laptop.storeMove("codex/work", &p); err != nil {
		t.Fatal(err)
	}
	if err := laptop.CancelMove(ctx, "codex", "work"); err != nil {
		t.Fatal(err)
	}
	if readFile(t, cred) != body || len(laptop.pendingMoves()) != 0 {
		t.Fatal("a cancelled move did not bring the seat back")
	}
	// A late copy of the cancelled transfer is refused.
	if rc, err := poco.ReceiveSeat("laptop", SeatTransfer{Transfer: p.Transfer, Provider: "codex", Name: "work",
		Credential: "auth.json", Credentials: []byte(body)}); err != nil || !rc.Aborted || poco.isCoveySignin("codex", "work") {
		t.Fatalf("late copy: %+v %v", rc, err)
	}

	// A refusal (an invalid sign-in) puts the seat back at once.
	writeFile(t, cred, `{"tokens":{}}`)
	if _, err := laptop.MoveSeat(ctx, "codex", "work", "poco"); err == nil {
		t.Fatal("moved a seat with no credentials")
	}
	if !fileExists(cred) || len(laptop.pendingMoves()) != 0 {
		t.Fatal("a refused or failed move must leave the seat in use here")
	}
}

func TestReceiveSeatIsIdempotentAndAvoidsNameClash(t *testing.T) {
	poco, _ := newTestManager(t)
	writeFile(t, filepath.Join(poco.signinDir("codex", "work"), "auth.json"), `{"tokens":{"access_token":"mine"}}`)
	tr := SeatTransfer{Transfer: "0123456789abcdef", Provider: "codex", Name: "work", Account: "work", SeatID: "fedcba9876543210",
		Credential: "auth.json", Credentials: []byte(`{"tokens":{"access_token":"theirs"}}`)}
	a, err := poco.ReceiveSeat("laptop", tr)
	if err != nil || a.Name != "work-2" {
		t.Fatalf("first: %+v %v", a, err)
	}
	b, err := poco.ReceiveSeat("laptop", tr)
	if err != nil || b != a {
		t.Fatalf("retry: %+v %v", b, err)
	}
	if got := readFile(t, filepath.Join(poco.signinDir("codex", "work"), "auth.json")); got != `{"tokens":{"access_token":"mine"}}` {
		t.Fatal("a received seat overwrote another sign-in")
	}
	if _, err := poco.ReceiveSeat("", tr); err == nil {
		t.Fatal("a seat from no device was accepted")
	}
}

func TestBorrowerKeepsOrHandsSeatToThirdDevice(t *testing.T) {
	ctx := context.Background()
	laptop, _ := newTestManager(t)
	poco, _ := newTestManager(t)
	dubai, _ := newTestManager(t)
	laptop.PeerJSON = seatPeers("laptop", map[string]*Manager{"poco": poco, "dubai": dubai}, nil)
	poco.PeerJSON = seatPeers("poco", map[string]*Manager{"laptop": laptop, "dubai": dubai}, nil)
	for _, n := range []string{"gymfi", "gymfi-2"} {
		writeFile(t, filepath.Join(laptop.signinDir("codex", n), "auth.json"), `{"tokens":{"access_token":"`+n+`"}}`)
	}
	_ = laptop.setSeat("codex", "gymfi-2", seatMeta{Account: "gymfi"})

	// Borrow seat 2: the borrower sees it as a seat of gymfi, and the laptop keeps seat 1.
	b, err := poco.acquireSignin(ctx, Borrow{Provider: "codex", Name: "gymfi-2", Peer: "laptop"})
	if err != nil {
		t.Fatal(err)
	}
	if m := poco.seatMetas()[leaseKey("codex", b.Local)]; m.Account != "gymfi" || m.Home != "laptop" || m.ID == "" {
		t.Fatalf("borrowed seat record: %+v", m)
	}
	if _, err := laptop.signinEnv("codex", "gymfi"); err != nil {
		t.Fatalf("lending seat 2 blocked seat 1: %v", err)
	}

	// Hand it to dubai: the laptop forgets it, dubai becomes its holder and home.
	rc, err := poco.ReturnSeatTo(ctx, "codex", b.Local, "dubai")
	if err != nil {
		t.Fatal(err)
	}
	if rc.Name != "gymfi-2" || !dubai.isCoveySignin("codex", "gymfi-2") || dubai.seatMetas()["codex/gymfi-2"].Account != "gymfi" {
		t.Fatalf("dubai: %+v %+v", rc, dubai.seatMetas())
	}
	if laptop.isCoveySignin("codex", "gymfi-2") || laptop.leases()["codex/gymfi-2"].active() {
		t.Fatal("the lender kept a seat its borrower handed on")
	}
	if poco.heldBorrow("codex", b.Local) != nil || poco.isCoveySignin("codex", "gymfi-2") {
		t.Fatal("the borrower kept a copy")
	}

	// dubai is a server agent: it lends every seat it keeps without a Lend setting.
	ds := dubai.Settings()
	ds.Role = RoleServer
	if err := dubai.SaveSettings(ds); err != nil {
		t.Fatal(err)
	}
	if got := dubai.Lendables(); len(got) != 1 || got[0].Name != "gymfi-2" {
		t.Fatalf("cloud lendables: %+v", got)
	}
	b2, err := poco.acquireSignin(ctx, Borrow{Provider: "codex", Name: "gymfi-2", Peer: "dubai"})
	if err != nil {
		t.Fatal(err)
	}
	// Keep it: poco becomes its home; dubai forgets it.
	name, err := poco.KeepSeat(ctx, "codex", b2.Local)
	if err != nil || name != "gymfi-2" || !poco.isCoveySignin("codex", "gymfi-2") {
		t.Fatalf("keep: %q %v", name, err)
	}
	if dubai.isCoveySignin("codex", "gymfi-2") {
		t.Fatal("the server agent kept a seat its borrower kept")
	}
	if _, err := os.Stat(poco.heldBorrowDir(heldBorrow{Borrow: Borrow{Provider: "codex", Local: b2.Local}})); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the borrowed copy's folder was left behind")
	}
}
