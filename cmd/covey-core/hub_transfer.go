//go:build !slim || agents || mcp

// `covey hub export` and `covey hub import`: this device's agent seats, profiles and credentials in one encrypted file, through the running Covey agent.
package main

import (
	"bufio"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/term"

	"covey/internal/agentchat"
)

// hubTransfer runs one export or import. Secrets are asked on a terminal without echo, or read
// one per line from a pipe: the passphrase, then for an export the credentials PIN (an empty
// line when this device has none).
func hubTransfer(state, action string, args []string, in *os.File) error {
	path, secrets := "", false
	for _, a := range args {
		switch {
		case a == "--credentials" && action == "export":
			secrets = true
		case path == "" && !strings.HasPrefix(a, "-"):
			path = a
		default:
			return errors.New(hubUsage)
		}
	}
	if path == "" {
		return errors.New(hubUsage)
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	lines := bufio.NewReader(in)
	ask := func(prompt string) (string, error) {
		if fd := int(in.Fd()); term.IsTerminal(fd) {
			fmt.Fprint(os.Stderr, prompt+": ")
			b, err := term.ReadPassword(fd)
			fmt.Fprintln(os.Stderr)
			return string(b), err
		}
		s, err := lines.ReadString('\n')
		if s != "" {
			err = nil
		}
		return strings.TrimRight(s, "\r\n"), err
	}
	c := newChatClient(state, 0)
	var res agentchat.AgentsTransfer
	if action == "import" {
		req := agentchat.AgentsImportRequest{Path: path}
		if info, err := os.Stat(path); err != nil {
			return err
		} else if !info.IsDir() {
			if req.Passphrase, err = ask("Passphrase of the export"); err != nil {
				return err
			}
		}
		if err := c.call("", http.MethodPost, agentchat.Prefix+"/agents/import", req, &res); err != nil {
			return err
		}
		return output(res)
	}
	req := agentchat.AgentsExportRequest{Folder: path, Secrets: secrets}
	if req.Passphrase, err = ask("New passphrase (8 characters or more)"); err != nil {
		return err
	}
	if term.IsTerminal(int(in.Fd())) {
		if again, err := ask("Repeat the passphrase"); err != nil {
			return err
		} else if again != req.Passphrase {
			return errors.New("the passphrases do not match")
		}
	}
	if req.PIN, err = ask("Covey credentials PIN (empty when none is set)"); err != nil {
		return err
	}
	if err := c.call("", http.MethodPost, agentchat.Prefix+"/agents/export", req, &res); err != nil {
		return err
	}
	return output(res)
}
