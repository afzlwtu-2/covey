package sshserver

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestHandleMTLSConnExecAndPTY(t *testing.T) {
	dir := t.TempDir()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	srvErr := make(chan error, 1)
	go func() {
		srvConn, aErr := ln.Accept()
		if aErr != nil {
			srvErr <- aErr
			return
		}
		srvErr <- HandleMTLSConn(ctx, srvConn, dir, "peer-1")
	}()

	cliConn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	conn, chans, reqs, err := ssh.NewClientConn(cliConn, "peer-1", &ssh.ClientConfig{
		User:            "covey",
		Auth:            []ssh.AuthMethod{},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
	})
	if err != nil {
		_ = cliConn.Close()
		t.Fatalf("NewClientConn: %v", err)
	}
	client := ssh.NewClient(conn, chans, reqs)
	defer client.Close()

	sess, err := client.NewSession()
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer sess.Close()
	out, err := sess.CombinedOutput("printf hello-agent-ssh")
	if err != nil {
		t.Fatalf("CombinedOutput: %v (%s)", err, out)
	}
	if strings.TrimSpace(string(out)) != "hello-agent-ssh" {
		t.Fatalf("unexpected output %q", out)
	}
	_ = client.Close()
	if err := <-srvErr; err != nil {
		t.Fatalf("HandleMTLSConn error: %v", err)
	}
}

func TestPersistedSSHHostKeySurvivesLateTermuxSetup(t *testing.T) {
	dir := t.TempDir()
	stateKey := filepath.Join(dir, "covey", "key")
	termuxKey := filepath.Join(dir, "termux", "key")
	original, err := persistedHostKey(stateKey, termuxKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := persistedHostKey(termuxKey); err != nil {
		t.Fatal(err)
	}
	afterSetup, err := persistedHostKey(stateKey, termuxKey)
	if err != nil {
		t.Fatal(err)
	}
	if ssh.FingerprintSHA256(original.PublicKey()) != ssh.FingerprintSHA256(afterSetup.PublicKey()) {
		t.Fatal("Termux setup changed the pinned SSH host key")
	}
}

func TestPersistedSSHHostKeyWithoutHardLinks(t *testing.T) {
	linkFile = func(string, string) error { return &os.LinkError{Op: "link", Err: syscall.EACCES} }
	t.Cleanup(func() { linkFile = os.Link })
	path := filepath.Join(t.TempDir(), "ssh", "key")
	first, err := persistedHostKey(path)
	if err != nil {
		t.Fatalf("host key must be created when hard links are refused: %v", err)
	}
	second, err := persistedHostKey(path)
	if err != nil {
		t.Fatal(err)
	}
	if ssh.FingerprintSHA256(first.PublicKey()) != ssh.FingerprintSHA256(second.PublicKey()) {
		t.Fatal("host key changed between loads")
	}
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("host key file mode: %v %v", st, err)
	}
}
