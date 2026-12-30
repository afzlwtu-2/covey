//go:build !slim || files

package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"covey/internal/archive"

	"golang.org/x/sys/unix"
)

type fileOpRequest struct {
	Sources []string `json:"sources"`
	Archive string   `json:"archive"`
	Target  string   `json:"target_dir"`
	Name    string   `json:"name"`
	Format  string   `json:"format"`
	Path    string   `json:"path"`
}

func readFileOpRequest() (fileOpRequest, error) {
	var req fileOpRequest
	raw, err := io.ReadAll(io.LimitReader(os.Stdin, (1<<20)+1))
	if err != nil || len(raw) > 1<<20 || json.Unmarshal(raw, &req) != nil {
		return req, errors.New("invalid file operation request")
	}
	return req, nil
}

func absolute(paths ...string) error {
	for _, p := range paths {
		if !filepath.IsAbs(p) || strings.ContainsRune(p, 0) {
			return errors.New("file operations need absolute local paths")
		}
	}
	return nil
}

// archiveCommand creates (zip, tar, tar.gz) and extracts archives on local paths.
func archiveCommand(args []string) error {
	if len(args) != 2 {
		return errors.New("archive create|extract")
	}
	req, err := readFileOpRequest()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	switch args[1] {
	case "create":
		if err := absolute(append(req.Sources, req.Target)...); err != nil {
			return err
		}
		sum, err := archive.Create(ctx, req.Sources, filepath.Clean(req.Target), req.Name, req.Format)
		if err != nil {
			return err
		}
		return output(sum)
	case "extract":
		if err := absolute(req.Archive, req.Target); err != nil {
			return err
		}
		sum, err := archive.Extract(ctx, filepath.Clean(req.Archive), filepath.Clean(req.Target))
		if err != nil {
			return err
		}
		return output(sum)
	default:
		return errors.New("unknown archive operation")
	}
}

// fsCommand holds small local operations that the platform file APIs lack.
func fsCommand(args []string) error {
	if len(args) != 2 || args[1] != "rename" {
		return errors.New("fs rename")
	}
	req, err := readFileOpRequest()
	if err != nil {
		return err
	}
	if err := absolute(req.Path); err != nil {
		return err
	}
	name := req.Name
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") || len(name) > 255 {
		return errors.New("choose a name without slashes")
	}
	dir, old := filepath.Split(filepath.Clean(req.Path))
	if old == name {
		return output(true)
	}
	parent, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer parent.Close()
	fd := int(parent.Fd())
	err = unix.Renameat2(fd, old, fd, name, unix.RENAME_NOREPLACE)
	if errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.EPERM) {
		// Shared storage on some Android versions lacks renameat2 flags.
		if _, serr := os.Lstat(filepath.Join(dir, name)); serr == nil {
			return errors.New("an item with that name already exists")
		}
		err = unix.Renameat(fd, old, fd, name)
	}
	if errors.Is(err, unix.EEXIST) {
		return errors.New("an item with that name already exists")
	}
	if err != nil {
		return err
	}
	return output(map[string]string{"path": filepath.Join(dir, name)})
}
