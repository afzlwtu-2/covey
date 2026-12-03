package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"time"

	"covey/internal/storage"
)

const groupUsage = "group list | group save - (JSON on stdin) | group remove ID | group assign DEVICE GROUP|none"

// groupCommand manages device groups and which group each device (paired peer or SSH-only
// host) is in.
func groupCommand(s *storage.Store, a []string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if len(a) < 2 {
		return errors.New(groupUsage)
	}
	switch a[1] {
	case "list":
		groups, err := s.DeviceGroups(ctx)
		if err != nil {
			return err
		}
		members := map[string]string{}
		for _, g := range groups {
			ids, err := s.GroupMembers(ctx, g.ID)
			if err != nil {
				return err
			}
			for _, id := range ids {
				members[id] = g.ID
			}
		}
		return output(map[string]any{"groups": groups, "members": members, "choices": storage.AccessResources})
	case "save":
		if len(a) != 3 || a[2] != "-" {
			return errors.New(groupUsage)
		}
		var g storage.DeviceGroup
		if err := json.NewDecoder(io.LimitReader(os.Stdin, 16384)).Decode(&g); err != nil {
			return err
		}
		saved, err := s.SaveDeviceGroup(ctx, g)
		if err != nil {
			return err
		}
		return output(saved)
	case "remove":
		if len(a) != 3 {
			return errors.New(groupUsage)
		}
		if err := s.DeleteDeviceGroup(ctx, a[2]); err != nil {
			return err
		}
		return output(map[string]bool{"removed": true})
	case "assign":
		if len(a) != 4 {
			return errors.New(groupUsage)
		}
		group := a[3]
		if group == "none" {
			group = ""
		}
		if err := s.SetPeerGroup(ctx, a[2], group); err != nil {
			return err
		}
		return output(map[string]string{"device": a[2], "group": group})
	}
	return errors.New(groupUsage)
}
