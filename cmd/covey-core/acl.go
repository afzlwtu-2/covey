package main

import (
	"context"
	"covey/internal/storage"
	"covey/protocol"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"time"
)

type aclSnapshot struct {
	Policy      storage.ACLPolicy           `json:"policy"`
	PeerTags    map[string][]string         `json:"peer_tags"`
	Evaluations []storage.PeerACLEvaluation `json:"evaluations"`
}

func buildACLSnapshot(ctx context.Context, s *storage.Store) (aclSnapshot, error) {
	policy, err := s.ACLPolicy(ctx)
	if err != nil {
		return aclSnapshot{}, err
	}
	peers, err := s.Peers()
	if err != nil {
		return aclSnapshot{}, err
	}
	peerTags := map[string][]string{}
	evals := make([]storage.PeerACLEvaluation, 0, len(peers))
	for _, p := range peers {
		if p.Status == "revoked" {
			continue
		}
		ev, err := s.EvaluatePeerACL(ctx, p.ID)
		if err != nil {
			continue
		}
		ev.Name = protocol.DeviceDisplayName(ev.Name)
		peerTags[p.ID] = ev.Tags
		evals = append(evals, ev)
	}
	return aclSnapshot{Policy: policy, PeerTags: peerTags, Evaluations: evals}, nil
}

func aclCommand(s *storage.Store, a []string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if len(a) == 1 {
		snap, err := buildACLSnapshot(ctx, s)
		if err != nil {
			return err
		}
		return output(snap)
	}
	if len(a) == 3 && a[1] == "set" && a[2] == "-" {
		var policy storage.ACLPolicy
		dec := json.NewDecoder(io.LimitReader(os.Stdin, 1<<20))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&policy); err != nil {
			return err
		}
		if dec.Decode(new(any)) != io.EOF {
			return errors.New("invalid ACL payload")
		}
		if _, err := s.SaveACLPolicy(ctx, policy); err != nil {
			return err
		}
		snap, err := buildACLSnapshot(ctx, s)
		if err != nil {
			return err
		}
		return output(snap)
	}
	if len(a) == 3 && a[1] == "preset" && a[2] == "trusted" {
		cur, err := s.ACLPolicy(ctx)
		if err != nil {
			return err
		}
		preset := storage.PresetTrustedACLPolicy()
		preset.TailnetPairTags = cur.TailnetPairTags
		if _, err = s.SaveACLPolicy(ctx, preset); err != nil {
			return err
		}
		snap, err := buildACLSnapshot(ctx, s)
		if err != nil {
			return err
		}
		return output(snap)
	}
	if len(a) == 3 && a[1] == "eval" {
		ev, err := s.EvaluatePeerACL(ctx, a[2])
		if err != nil {
			return err
		}
		ev.Name = protocol.DeviceDisplayName(ev.Name)
		return output(ev)
	}
	return errors.New("acl [set - | preset trusted | eval PEER]")
}

func peerTagsCommand(s *storage.Store, a []string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if len(a) < 2 || len(a) > 3 {
		return errors.New("peer-tags PEER [TAG1,TAG2|none|-]")
	}
	if len(a) == 2 {
		tags, err := s.PeerTags(ctx, a[1])
		if err != nil {
			return err
		}
		return output(map[string]any{"peer_id": a[1], "tags": tags})
	}
	var tags []string
	if a[2] == "-" {
		dec := json.NewDecoder(io.LimitReader(os.Stdin, 16384))
		if err := dec.Decode(&tags); err != nil {
			return err
		}
	} else if a[2] != "none" && strings.TrimSpace(a[2]) != "" {
		for _, part := range strings.Split(a[2], ",") {
			if tr := strings.TrimSpace(part); tr != "" {
				tags = append(tags, tr)
			}
		}
	}
	saved, err := s.SetPeerTags(ctx, a[1], tags)
	if err != nil {
		return err
	}
	return output(map[string]any{"peer_id": a[1], "tags": saved})
}

// accessCommand reads or sets what one paired device may use on this device:
//
//	access PEER                 the explicit grant (if any) and what is allowed now
//	access PEER set a,b,c|none  replace the grant; none allows nothing
//	access PEER reset           follow ACL rules and tags again
//	access PEER start           turn what is allowed now into an explicit grant
func accessCommand(s *storage.Store, a []string) error {
	if len(a) < 2 || len(a) > 4 {
		return errors.New("access PEER [set LIST|none | reset | start]")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if len(a) >= 3 {
		switch a[2] {
		case "set":
			if len(a) != 4 {
				return errors.New("access PEER set a,b,c|none")
			}
			var list []string
			if a[3] != "none" {
				for _, part := range strings.Split(a[3], ",") {
					if part = strings.TrimSpace(part); part != "" {
						list = append(list, part)
					}
				}
			}
			if _, err := s.SetPeerAccess(ctx, a[1], list); err != nil {
				return err
			}
		case "reset":
			if err := s.ResetPeerAccess(ctx, a[1]); err != nil {
				return err
			}
		case "start":
			if _, err := s.StartPeerAccess(ctx, a[1]); err != nil {
				return err
			}
		default:
			return errors.New("access PEER [set LIST|none | reset | start]")
		}
	}
	acc, err := s.PeerAccess(ctx, a[1])
	if err != nil {
		return err
	}
	ev, err := s.EvaluatePeerACL(ctx, a[1])
	if err != nil {
		return err
	}
	return output(map[string]any{"peer": a[1], "explicit": acc.Explicit, "granted": acc.Resources, "choices": storage.AccessResources, "decisions": ev.Decisions, "tags": ev.Tags})
}

// desktopAccessCommand reads or sets a peer's remote desktop level:
// desktop-access PEER [none|view|control].
func desktopAccessCommand(s *storage.Store, a []string) error {
	if len(a) < 2 || len(a) > 3 {
		return errors.New("usage: desktop-access PEER [none|view|control]")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if len(a) == 3 {
		if err := s.SetDesktopAccess(ctx, a[1], a[2]); err != nil {
			return err
		}
	}
	level, err := s.DesktopAccess(ctx, a[1])
	if err != nil {
		return err
	}
	return output(map[string]string{"peer": a[1], "level": level})
}
