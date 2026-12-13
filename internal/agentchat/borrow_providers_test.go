// Exercises portable Qwen OAuth and Antigravity keyrings with synthetic credentials.
package agentchat

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

func TestBorrowQwenProfiles(t *testing.T) {
	for _, c := range []struct {
		file, token string
	}{
		{qwenOAuthFile, `{"access_token":"synthetic","refresh_token":"rotate","expiry_date":2010000000000}`},
		{qwenSubscriptionFile, `{"tokens":{"access_token":"synthetic","refresh_token":"rotate","expiresAt":2010000000000}}`},
	} {
		t.Run(c.file, func(t *testing.T) {
			owner, _ := newTestManager(t)
			borrower, _ := newTestManager(t)
			from := filepath.Join(owner.defaultLoanDir("qwen"), c.file)
			writeFile(t, from, c.token)
			if err := owner.SaveSettings(Settings{Lend: []string{"qwen/" + defaultLoanProfile}}); err != nil {
				t.Fatal(err)
			}
			if offers := owner.Lendables(); len(offers) != 1 || offers[0].Provider != "qwen" {
				t.Fatalf("the lender did not offer Qwen: %v", offers)
			}
			borrower.PeerJSON = peerJSONTo(owner, "phone")
			ctx := context.Background()
			b, err := borrower.acquireSignin(ctx, Borrow{Provider: "qwen", Name: defaultLoanProfile, Peer: "owner"})
			if err != nil {
				t.Fatal(err)
			}
			p := Provider{ID: "qwen", Protocol: ProtoACP, Command: []string{"qwen", "--acp"}}
			if _, _, err := owner.prepareAccount(ctx, p, ""); !errors.Is(err, ErrBusy) {
				t.Fatalf("owner was not locked: %v", err)
			}
			if _, err := os.Stat(from); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("owner token remained visible to Qwen")
			}
			ap, release, err := borrower.prepareAccount(ctx, p, b.Local)
			if err != nil {
				t.Fatal(err)
			}
			release()
			dir := ap.Env["QWEN_HOME"]
			if dir == "" || qwenAuthSetting(dir) != qwenLoanKind(c.file) ||
				ap.Command[len(ap.Command)-1] != qwenLoanKind(c.file) {
				t.Fatal("borrowed Qwen launch does not select its native credential")
			}
			if got := expiryOf("qwen", []byte(readFile(t, filepath.Join(dir, c.file)))); got.Access != 2010000000 || got.Refresh != 0 {
				t.Fatalf("expiry was reported incorrectly: %+v", got)
			}
			if err := borrower.returnSignin(ctx, "qwen", b.Local); !errors.Is(err, ErrBusy) {
				t.Fatalf("running Qwen sign-in could be returned: %v", err)
			}
			ap.finish()
			fresh := c.token + "\n"
			writeFile(t, filepath.Join(dir, c.file), fresh)
			if err := borrower.returnSignin(ctx, "qwen", b.Local); err != nil {
				t.Fatal(err)
			}
			if readFile(t, from) != fresh {
				t.Fatal("owner did not receive Qwen's updated file")
			}
			if _, err := os.Stat(filepath.Join(dir, c.file)); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("borrower kept its Qwen credential")
			}
		})
	}
}

func TestBorrowAgyUsesPrivateKeyringAndReturnsRefresh(t *testing.T) {
	owner, _ := newTestManager(t)
	borrower, _ := newTestManager(t)
	if borrower.Launcher.lookPath("dbus-daemon") == "" {
		t.Skip("dbus-daemon required")
	}
	name := "work"
	initial := `{"token":{"access_token":"synthetic","refresh_token":"rotate","expiry":"2034-01-01T00:00:00Z"}}`
	refreshed := `{"token":{"access_token":"new","refresh_token":"rotated"}}`
	item := ssStored{Label: "Test login", Value: []byte(initial), Attributes: map[string]string{"service": "covey-test", "username": "synthetic"}}
	raw, _ := json.Marshal(ssFile{Items: []ssStored{item}})
	from := owner.agyKeyringFile(name)
	writeFile(t, from, string(raw))
	owner.mergeWarmup("agy", name, map[string]int64{"5h": time.Now().Add(time.Hour).Unix()})
	if err := owner.SaveSettings(Settings{Lend: []string{"agy/" + name}}); err != nil {
		t.Fatal(err)
	}
	borrower.PeerJSON = peerJSONTo(owner, "phone")
	ctx := context.Background()
	b, err := borrower.acquireSignin(ctx, Borrow{Provider: "agy", Name: name, Peer: "owner"})
	if err != nil {
		t.Fatal(err)
	}
	p := Provider{ID: "agy", Protocol: ProtoACP, Command: []string{"agy", "acp"}}
	if _, _, err := owner.prepareAccount(ctx, p, name); err == nil {
		t.Fatal("owner could launch the parked keyring")
	}
	if _, err := os.Stat(from); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("owner keyring was not parked")
	}
	ap, release, err := borrower.prepareAccount(ctx, p, b.Local)
	if err != nil {
		t.Fatal(err)
	}
	release()
	conn, err := dbus.Connect(ap.Env["DBUS_SESSION_BUS_ADDRESS"])
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	service := conn.Object(ssName, ssPath)
	var session dbus.ObjectPath
	if err := service.Call(ssService+".OpenSession", 0, "plain", dbus.MakeVariant("")).Store(new(dbus.Variant), &session); err != nil {
		t.Fatal(err)
	}
	var items, locked []dbus.ObjectPath
	if err := service.Call(ssService+".SearchItems", 0, item.Attributes).Store(&items, &locked); err != nil || len(items) != 1 {
		t.Fatalf("borrowed keyring item was unavailable: %v", err)
	}
	object := conn.Object(ssName, items[0])
	if err := object.Call(ssItem+".SetSecret", 0, ssSecret{Session: session, Value: []byte(refreshed), ContentType: "text/plain"}).Err; err != nil {
		t.Fatal(err)
	}
	if borrower.warmupReceipts("agy", b.Local)["5h"] <= time.Now().Unix() {
		t.Fatal("Antigravity warm-up state was not carried")
	}
	if err := borrower.returnSignin(ctx, "agy", b.Local); !errors.Is(err, ErrBusy) {
		t.Fatalf("running Antigravity sign-in could be returned: %v", err)
	}
	ap.finish()
	if err := borrower.returnSignin(ctx, "agy", b.Local); err != nil {
		t.Fatal(err)
	}
	got, ok := owner.agySecret(name)
	if !ok || string(got.Value) != refreshed {
		t.Fatal("owner did not receive Antigravity's refreshed keyring item")
	}
}
