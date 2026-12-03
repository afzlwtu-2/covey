package main

import (
	"context"
	"errors"
	"strings"

	"covey/internal/client"
	"covey/internal/storage"
	"covey/protocol"
)

const introduceUsage = "introduce TARGET OTHER [--group ID | --access a,b|none] [--remove]   make TARGET pair with OTHER on this device's word"

// introduceCommand runs against TARGET (already connected as cl): it tells TARGET to pair with
// OTHER, another device this device is paired with. Run it once for each side.
func introduceCommand(ctx context.Context, s *storage.Store, cl *client.Client, a []string) error {
	if len(a) < 3 {
		return errors.New(introduceUsage)
	}
	other, err := s.Peer(a[2])
	if err != nil || other.Status != "paired" {
		return errors.New("the device to introduce must be paired with this device")
	}
	req := protocol.IntroduceRequest{Action: "add", Peer: protocol.IntroducedPeer{ID: other.ID, Name: other.Name}}
	group := storage.GroupOwner
	var access []string
	explicitAccess := false
	for i := 3; i < len(a); i++ {
		switch a[i] {
		case "--remove":
			req.Action = "remove"
		case "--group":
			if i+1 >= len(a) {
				return errors.New(introduceUsage)
			}
			i++
			group = a[i]
		case "--access":
			if i+1 >= len(a) {
				return errors.New(introduceUsage)
			}
			i++
			explicitAccess = true
			if a[i] != "none" {
				for _, part := range strings.Split(a[i], ",") {
					if part = strings.TrimSpace(part); part != "" {
						access = append(access, part)
					}
				}
			}
		default:
			return errors.New(introduceUsage)
		}
	}
	if req.Action == "add" {
		groups, gerr := s.DeviceGroups(ctx)
		if gerr != nil {
			return gerr
		}
		found := false
		for _, g := range groups {
			if g.ID == group {
				found = true
				req.Group = g.ID
				if !explicitAccess {
					access = g.Access
				}
			}
		}
		if !found {
			return errors.New("no such group")
		}
		req.Access = access
		if conn, cerr := s.Connection(other.ID, nil); cerr == nil {
			req.LAN, req.Tailnet = conn.LanEndpoint, conn.TailnetEndpoint
		}
	}
	res, err := cl.Introduce(ctx, req)
	if err != nil {
		return err
	}
	return output(res)
}
