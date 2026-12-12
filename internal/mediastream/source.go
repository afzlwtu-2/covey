// Source backed by an authenticated Covey peer client: stat, XXH64-checked ranges and the peer's own whole-file XXH64.
package mediastream

import (
	"context"
	"errors"
	"net/url"
	"regexp"
	"strconv"

	"covey/internal/client"
	"covey/internal/storage"
	"covey/protocol"
)

// PeerSource reads files through a paired device's /v1/files API, so the
// peer's grants, path checks, quotas and audit log apply to every byte.
type PeerSource struct{ Client *client.Client }

func (p PeerSource) Stat(ctx context.Context, root, rel string) (protocol.Entry, error) {
	var e protocol.Entry
	err := p.Client.JSON(ctx, "/v1/files/stat", url.Values{"root": {root}, "path": {rel}}, &e)
	return e, remoteError(err)
}

func (p PeerSource) ReadRange(ctx context.Context, root, rel string, offset, length int64) ([]byte, error) {
	data, err := p.Client.ReadRange(ctx, root, rel, offset, length)
	return data, remoteError(err)
}

// Digest asks the peer for the file's XXH64, computed there from its own copy.
func (p PeerSource) Digest(ctx context.Context, root, rel string) (string, error) {
	var m protocol.Manifest
	if err := p.Client.JSON(ctx, "/v1/files/manifest", url.Values{"root": {root}, "path": {rel}}, &m); err != nil {
		return "", remoteError(err)
	}
	if len(m.Entries) != 1 || m.Entries[0].Directory || m.Entries[0].XXH64 == "" {
		return "", errors.New("the peer did not report a single file checksum")
	}
	return m.Entries[0].XXH64, nil
}

var remoteStatus = regexp.MustCompile(`^remote (\d{3}): `)

// remoteError keeps the peer's HTTP status so the loopback server can pass a
// refusal (403, 400, 404) on to the player instead of retrying it.
func remoteError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, storage.ErrDenied) {
		return &RemoteError{Status: 403, Message: "this device is no longer paired"}
	}
	if m := remoteStatus.FindStringSubmatch(err.Error()); m != nil {
		status, _ := strconv.Atoi(m[1])
		return &RemoteError{Status: status, Message: err.Error()}
	}
	return err
}
