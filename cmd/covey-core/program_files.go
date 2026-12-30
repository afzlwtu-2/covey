//go:build !slim || files

// Commands of the Files add-on: this device's files, received files, and browsing and sending on a paired device.
package main

import (
	"context"
	"covey/internal/auth"
	"covey/internal/client"
	"covey/internal/server"
	"covey/internal/storage"
	"covey/internal/transfer"
	"covey/internal/transport"
	"covey/protocol"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/cespare/xxhash/v2"
)

func init() {
	builtIn["files"] = true
	agentServices["files"] = agentService{serve: func(e *agentEnv, srv *server.Server) {
		srv.Files, srv.SharedFiles = e.providers(), e.sharedFiles()
	}}
	addLocal(func(g *cliFlags, s *storage.Store, id *auth.Identity, a []string) error {
		return archiveCommand(a)
	}, "archive")
	addLocal(func(g *cliFlags, s *storage.Store, id *auth.Identity, a []string) error {
		return fsCommand(a)
	}, "fs")
	addLocal(func(g *cliFlags, s *storage.Store, id *auth.Identity, a []string) error {
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer cancel()
		return localFiles(ctx, *g.state, a)
	}, "local-files")
	addLocal(func(g *cliFlags, s *storage.Store, id *auth.Identity, a []string) error {
		inbox, e := transfer.ListSharedFileInbox(*g.state)
		if e != nil {
			return e
		}
		return output(inbox)
	}, "share-files")
	addRemote(func(ctx context.Context, c *command, cl *client.Client, candidate transport.Candidate, a []string) error {
		if c.selectedTransport != "lan" || !candidate.Direct {
			return errors.New("Termux file management needs a local network connection")
		}
		if !slices.Contains(c.verifiedDevice.Features, protocol.TermuxFilesFeature) {
			return errors.New("update the Termux companion to enable copying and moving files")
		}
		if a[0] == "file-push" {
			return pushTermuxFiles(ctx, cl, a)
		}
		return removeTermuxFiles(ctx, cl, a)

	}, "file-push", "file-remove")
	addRemote(func(ctx context.Context, c *command, cl *client.Client, candidate transport.Candidate, a []string) error {
		if len(a) != 3 {
			return errors.New("send-file PEER LOCAL_FILE")
		}
		if !slices.Contains(c.verifiedDevice.Features, "quick-share-file-v1") {
			return errors.New("the selected device does not support receiving files")
		}
		source, err := os.Open(a[2])
		if err != nil {
			return err
		}
		defer source.Close()
		info, err := source.Stat()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Size() > transfer.MaxSharedFileBytes {
			return errors.New("send a single regular file up to 64 MiB")
		}
		hash := xxhash.New()
		if n, err := io.Copy(hash, io.LimitReader(source, info.Size()+1)); err != nil {
			return err
		} else if n != info.Size() {
			return errors.New("source changed while hashing")
		}
		if _, err := source.Seek(0, io.SeekStart); err != nil {
			return err
		}
		want := transfer.SharedFile{Name: info.Name(), Size: info.Size(), XXH64: fmt.Sprintf("%016x", hash.Sum64())}
		var receipt transfer.SharedFile
		sendCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		progress := &fileSendProgress{source: source, total: want.Size}
		if err := cl.SendSharedFile(sendCtx, want.Name, want.XXH64, want.Size, progress, &receipt); err != nil {
			return err
		}
		if receipt != want {
			return errors.New("the peer returned unexpected file verification")
		}
		return output(receipt)
	}, "send-file")
	addRemote(func(ctx context.Context, c *command, cl *client.Client, candidate transport.Candidate, a []string) error {
		if len(a) < 3 || len(a) > 4 {
			return errors.New("send-folder PEER LOCAL_FOLDER [none|gzip]")
		}
		if !slices.Contains(c.verifiedDevice.Features, transfer.SharedFolderFeature) {
			return errors.New("the selected device does not support receiving folders")
		}
		codec := "gzip"
		if len(a) == 4 {
			codec = a[3]
		}
		receipt, err := sendSharedFolder(ctx, cl, a[2], codec)
		if err != nil {
			return err
		}
		return output(receipt)
	}, "send-folder")
	addRemote(func(ctx context.Context, c *command, cl *client.Client, candidate transport.Candidate, a []string) error {
		var roots []protocol.Root
		if err := cl.JSON(ctx, "/v1/files/roots", nil, &roots); err != nil {
			return err
		}
		return output(roots)
	}, "roots")
	addRemote(func(ctx context.Context, c *command, cl *client.Client, candidate transport.Candidate, a []string) error {
		if !slices.Contains(c.verifiedDevice.Features, protocol.TerminalFilesFeature) {
			return errors.New("the peer must support tmux folder access with Agent SSH enabled")
		}
		switch len(a) {
		case 2:
			var folders protocol.TerminalFolders
			if err := cl.JSON(ctx, protocol.TerminalFilesPath, nil, &folders); err != nil {
				return err
			}
			return output(folders)
		case 4:
			var result map[string]bool
			if err := cl.PostJSON(ctx, protocol.TerminalFilesPath, protocol.TerminalFolder{Root: a[2], Path: a[3]}, &result); err != nil {
				return err
			}
			return output(result)
		default:
			return errors.New("terminal-files PEER [ROOT PATH]")
		}
	}, "terminal-files")
	addRemote(func(ctx context.Context, c *command, cl *client.Client, candidate transport.Candidate, a []string) error {
		if len(a) != 4 {
			return errors.New("preview PEER ROOT PATH")
		}
		var meta protocol.Entry
		if err := cl.JSON(ctx, "/v1/files/stat", url.Values{"root": {a[2]}, "path": {a[3]}}, &meta); err != nil {
			return err
		}
		if meta.Kind != "file" {
			return errors.New("select a regular file")
		}
		data, e := cl.ReadRange(ctx, a[2], a[3], 0, min(meta.Size, textPreviewLimit))
		if e != nil {
			return e
		}
		text := strings.ToValidUTF8(string(trimPartialRune(data, meta.Size > textPreviewLimit)), "�")
		if strings.ContainsRune(text, 0) {
			text = "Binary file. Download to open with another application."
		}
		return output(map[string]any{"name": meta.Name, "text": text, "truncated": meta.Size > textPreviewLimit, "limit": textPreviewLimit})
	}, "preview")
	addRemote(func(ctx context.Context, c *command, cl *client.Client, candidate transport.Candidate, a []string) error {
		if len(a) < 3 || len(a) > 5 {
			return errors.New("list|stat PEER ROOT [RELATIVE_PATH] [PAGE]")
		}
		rel := "."
		if len(a) > 3 {
			rel = a[3]
		}
		q := url.Values{"root": {a[2]}, "path": {rel}}
		if len(a) > 4 {
			q.Set("page", a[4])
		}
		var v any
		if err := cl.JSON(ctx, "/v1/files/"+a[0], q, &v); err != nil {
			return err
		}
		return output(v)
	}, "list", "stat")
	addPeer(func(ctx context.Context, g *cliFlags, c *command, peerID string, a []string) error {
		c.wakeFallback = true
		snapshot := os.Getenv("COVEY_PULL_LAN")
		if *g.requirePullPolicy && snapshot == "" {
			return errors.New("Android download network policy is unavailable")
		}
		return c.runPull(a, peerID, pullRoutes{
			stateDir: *g.state, iface: *g.iface, cidr: *g.cidr, controlSocket: *g.controlSocket,
			tailnetMode: *g.tailnetMode, wgBackend: *g.wgBackend,
			manualLAN: *g.manualLANContext || isManualLAN(*g.iface), wgTunnelOnly: *g.wgTunnelOnly,
			policy: pullPolicy{snapshot: snapshot},
		})
	}, "pull", "pull-tar")
}
