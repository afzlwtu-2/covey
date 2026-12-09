// shell_user_test.go checks the shudo client's framing against a fake Covey app.
package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestShellUserClientRoundTrip(t *testing.T) {
	state := t.TempDir()
	ln, err := net.Listen("unix", filepath.Join(state, shellUserSocket))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	got := make(chan shellUserRequest, 1)
	stdinSeen := make(chan string, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		kind, raw, err := readShellFrame(c)
		if err != nil || kind != shellFrameRequest {
			return
		}
		var req shellUserRequest
		_ = json.Unmarshal(raw, &req)
		got <- req
		var in bytes.Buffer
		for {
			kind, payload, err := readShellFrame(c)
			if err != nil {
				return
			}
			if kind == shellFrameStdin {
				in.Write(payload)
			}
			if kind == shellFrameEOF {
				break
			}
		}
		stdinSeen <- in.String()
		_ = writeShellFrame(c, shellFrameStdout, []byte("uid=2000(shell)\n"))
		_ = writeShellFrame(c, shellFrameStderr, []byte("warning\n"))
		var code [4]byte
		binary.BigEndian.PutUint32(code[:], 3)
		_ = writeShellFrame(c, shellFrameExit, code[:])
	}()

	conn, err := net.Dial("unix", filepath.Join(state, shellUserSocket))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var stdout, stderr bytes.Buffer
	code := runShellUser(conn, shellUserRequest{Argv: []string{"id", "a b"}, Cwd: "/sdcard"}, strings.NewReader("hello"), &stdout, &stderr, nil)
	if code != 3 {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	req := <-got
	if strings.Join(req.Argv, "|") != "id|a b" || req.Cwd != "/sdcard" {
		t.Fatalf("request %+v", req)
	}
	if s := <-stdinSeen; s != "hello" {
		t.Fatalf("stdin %q", s)
	}
	if stdout.String() != "uid=2000(shell)\n" || stderr.String() != "warning\n" {
		t.Fatalf("stdout %q stderr %q", stdout.String(), stderr.String())
	}
}

func TestShellUserClientReportsRefusalAndKill(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	sig := make(chan os.Signal, 1)
	killed := make(chan bool, 1)
	go func() {
		defer b.Close()
		if kind, _, err := readShellFrame(b); err != nil || kind != shellFrameRequest {
			return
		}
		sig <- os.Interrupt
		for {
			kind, _, err := readShellFrame(b)
			if err != nil {
				return
			}
			if kind == shellFrameKill {
				killed <- true
				break
			}
		}
		_ = writeShellFrame(b, shellFrameFail, []byte("Shizuku is not running"))
		var code [4]byte
		binary.BigEndian.PutUint32(code[:], 1)
		_ = writeShellFrame(b, shellFrameExit, code[:])
	}()
	var stderr bytes.Buffer
	code := runShellUser(a, shellUserRequest{}, nil, io.Discard, &stderr, sig)
	select {
	case <-killed:
	case <-time.After(2 * time.Second):
		t.Fatal("kill frame not sent")
	}
	if code != 1 || !strings.Contains(stderr.String(), "shudo: Shizuku is not running") {
		t.Fatalf("code %d stderr %q", code, stderr.String())
	}
}

func TestShellUserClientWithoutApp(t *testing.T) {
	if code := shellUserCommand(t.TempDir(), []string{"id"}); code != 1 {
		t.Fatalf("exit %d", code)
	}
}

func TestShellUserClientExplainsARefusedPeer(t *testing.T) {
	a, b := net.Pipe()
	go func() {
		_, _, _ = readShellFrame(b)
		_ = b.Close()
	}()
	var stderr bytes.Buffer
	if code := runShellUser(a, shellUserRequest{Argv: []string{"id"}}, nil, io.Discard, &stderr, nil); code != 1 || !strings.Contains(stderr.String(), "only Covey's own Termux") {
		t.Fatalf("code %d stderr %q", code, stderr.String())
	}
}
