package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"
)

// Introductions: a paired device the owner trusted with the "introduce" access can vouch for
// another device it is paired with, so that device and this one pair without an invitation.
// The introducer is the root of trust for the new device, so what it may give is limited by
// what it holds here, and it cannot hand on the right to introduce.

const peerIntroducedPrefix = "peer-introduced-v1:"

var introducedIDPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// MayIntroduce reports whether the device was explicitly given the right to introduce others.
// Neither ACL rules nor "rules are off" ever grant it.
func (s *Store) MayIntroduce(ctx context.Context, peer string) bool {
	p, err := s.Peer(peer)
	if err != nil || p.Status != "paired" {
		return false
	}
	acc, ok, err := s.explicitAccess(ctx, p.ID)
	return err == nil && ok && acc.allows("introduce")
}

// IntroducedBy returns the device that introduced a peer ("" when it paired directly).
func (s *Store) IntroducedBy(ctx context.Context, peer string) string {
	var by string
	if err := s.DB.QueryRowContext(ctx, "SELECT value FROM preferences WHERE key=?", peerIntroducedPrefix+peer).Scan(&by); err != nil {
		return ""
	}
	return by
}

// AddIntroducedPeer pairs the device on the introducer's word. already is true when it was
// paired before, in which case nothing changes. A device that was revoked here stays revoked.
func (s *Store) AddIntroducedPeer(ctx context.Context, introducer, id, name string, access []string, group string) (granted []string, already bool, err error) {
	if !s.MayIntroduce(ctx, introducer) {
		return nil, false, ErrDenied
	}
	if !introducedIDPattern.MatchString(id) || id == introducer {
		return nil, false, errors.New("invalid device to introduce")
	}
	if len(name) == 0 || len(name) > 128 {
		return nil, false, errors.New("invalid device name")
	}
	if existing, e := s.Peer(id); e == nil && existing.ID != "" {
		if existing.Status == "paired" {
			return nil, true, nil
		}
		return nil, false, fmt.Errorf("this device is %s here; remove it before introducing it again", existing.Status)
	}
	intro, _, err := s.explicitAccess(ctx, introducer)
	if err != nil {
		return nil, false, err
	}
	// What the introducer asks for, limited to what it holds, and never the right to introduce.
	want, err := normalizeAccess(access)
	if err != nil {
		return nil, false, err
	}
	for _, r := range want {
		if r != "introduce" && intro.allows(r) {
			granted = append(granted, r)
		}
	}
	if granted == nil {
		granted = []string{}
	}
	// Read the groups before the transaction: the store has one connection.
	knownGroup := false
	if group != "" {
		if groups, gerr := s.DeviceGroups(ctx); gerr == nil {
			knownGroup = slices.ContainsFunc(groups, func(g DeviceGroup) bool { return g.ID == group })
		}
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "INSERT INTO peers(id,name,status,expires) VALUES(?,?,'paired',0)", id, name); err != nil {
		return nil, false, err
	}
	// File roots: the introducer's own grants, with the same expiry and quota.
	if _, err = tx.ExecContext(ctx, `INSERT INTO grants(peer,root,browse,read,expires,quota)
		SELECT ?,root,browse,read,expires,quota FROM grants WHERE peer=? AND expires>?`, id, introducer, time.Now().Unix()); err != nil {
		return nil, false, err
	}
	b, _ := json.Marshal(granted)
	if _, err = tx.ExecContext(ctx, "INSERT INTO preferences(key,value) VALUES(?,?)", peerAccessPrefix+id, string(b)); err != nil {
		return nil, false, err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO preferences(key,value) VALUES(?,?)", peerIntroducedPrefix+id, introducer); err != nil {
		return nil, false, err
	}
	if knownGroup {
		if _, err = tx.ExecContext(ctx, "INSERT INTO preferences(key,value) VALUES(?,?)", peerGroupPrefix+id, group); err != nil {
			return nil, false, err
		}
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO audit(at,peer,action,scope) VALUES(?,?,?,?)", time.Now().Unix(), id, "introduced_by", introducer); err != nil {
		return nil, false, err
	}
	return granted, false, tx.Commit()
}

// RemoveIntroducedPeer takes back an introduction. It only removes a device this introducer
// introduced, so it cannot be used against a device the owner paired directly.
func (s *Store) RemoveIntroducedPeer(ctx context.Context, introducer, id string) error {
	if !s.MayIntroduce(ctx, introducer) {
		return ErrDenied
	}
	if by := s.IntroducedBy(ctx, id); by == "" || by != introducer {
		return ErrDenied
	}
	return s.RemovePeer(id)
}
