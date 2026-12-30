//go:build !slim || share

// Commands of the Text Share add-on.
package main

import (
	"context"
	"covey/internal/auth"
	"covey/internal/client"
	"covey/internal/storage"
	"covey/internal/transport"
	"covey/protocol"
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
)

func init() {
	builtIn["share"] = true
	addLocal(func(g *cliFlags, s *storage.Store, id *auth.Identity, a []string) error {
		inbox, e := s.TextInbox()
		if e != nil {
			return e
		}
		return output(inbox)
	}, "share-inbox")
	addLocal(func(g *cliFlags, s *storage.Store, id *auth.Identity, a []string) error {
		if len(a) != 3 {
			return errors.New("share-forget-text SENDER_ID MESSAGE_ID")
		}
		if err := s.ForgetText(a[1], a[2]); err != nil {
			return err
		}
		return output(map[string]string{"status": "removed"})
	}, "share-forget-text")
	addRemote(func(ctx context.Context, c *command, cl *client.Client, candidate transport.Candidate, a []string) error {
		if len(a) != 3 || a[2] != "-" {
			return errors.New("send-text PEER - (reads JSON containing a message ID and text from stdin)")
		}
		if !slices.Contains(c.verifiedDevice.Features, protocol.TextShareFeature) {
			return errors.New("the selected device does not support sharing text")
		}
		var req protocol.TextShareRequest
		dec := json.NewDecoder(io.LimitReader(os.Stdin, 6*protocol.MaxSharedTextBytes+256))
		if err := dec.Decode(&req); err != nil || dec.Decode(new(any)) != io.EOF {
			return errors.New("invalid shared text")
		}
		var receipt struct {
			ID string `json:"id"`
		}
		if err := cl.PostJSON(ctx, "/v1/share/text", req, &receipt); err != nil {
			return err
		}
		if receipt.ID != strings.ToLower(req.ID) {
			return errors.New("the peer returned a different message ID")
		}
		return output(receipt)
	}, "send-text")
}
