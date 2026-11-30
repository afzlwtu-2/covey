package protocol

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/netip"
	"strings"
	"time"
)

const invitationPrefix = "db1-"
const invitationCoreBytes = 68 // fingerprint (32), secret (32), UTC Unix seconds (4)

var invitationTailnet = netip.MustParsePrefix("100.64.0.0/10")

// InvitationCode encodes the information needed before authenticating the peer.
// The optional IPv4 footer is Tailscale (4 bytes), LAN (address and port, 6
// bytes), or LAN followed by Tailscale (10 bytes). Tailscale always uses 8731.
func InvitationCode(inv Invitation) (string, error) {
	fingerprint, err := hex.DecodeString(inv.ID)
	if err != nil || len(fingerprint) != 32 || inv.Version != 1 {
		return "", errors.New("invalid invitation fingerprint or version")
	}
	secret, err := base64.RawURLEncoding.Strict().DecodeString(inv.Token)
	if err != nil || len(secret) != 32 {
		return "", errors.New("invalid invitation secret")
	}
	expires := inv.Expires.Unix()
	if expires <= 0 || expires > 1<<32-1 {
		return "", errors.New("invalid invitation expiry")
	}
	payload := append(fingerprint, secret...)
	payload = binary.BigEndian.AppendUint32(payload, uint32(expires))
	if inv.LANEndpoint != "" {
		ep, err := netip.ParseAddrPort(inv.LANEndpoint)
		if err != nil || !ep.Addr().Is4() || !ep.Addr().IsPrivate() || ep.Port() == 0 {
			return "", errors.New("invalid invitation LAN endpoint")
		}
		ip := ep.Addr().As4()
		payload = append(payload, ip[:]...)
		payload = binary.BigEndian.AppendUint16(payload, ep.Port())
	}
	if inv.TailnetEndpoint != "" {
		ep, err := netip.ParseAddrPort(inv.TailnetEndpoint)
		if err != nil || !invitationTailnet.Contains(ep.Addr()) || ep.Port() != 8731 {
			return "", errors.New("invalid invitation Tailscale endpoint")
		}
		ip := ep.Addr().As4()
		payload = append(payload, ip[:]...)
	}
	return invitationPrefix + base64.RawURLEncoding.EncodeToString(payload), nil
}

// ParseInvitation accepts the current share code and the legacy JSON format.
func ParseInvitation(data []byte) (Invitation, error) {
	var inv Invitation
	text := strings.TrimSpace(string(data))
	code, compact := strings.CutPrefix(text, invitationPrefix)
	if !compact {
		err := json.Unmarshal([]byte(text), &inv)
		return inv, err
	}
	if len(code) > 104 {
		return inv, errors.New("invalid invitation length")
	}
	payload, err := base64.RawURLEncoding.Strict().DecodeString(code)
	if err != nil {
		return inv, errors.New("invalid invitation encoding")
	}
	switch len(payload) {
	case invitationCoreBytes, invitationCoreBytes + 4, invitationCoreBytes + 6, invitationCoreBytes + 10:
	default:
		return inv, errors.New("invalid invitation length")
	}
	core, footer := payload[:invitationCoreBytes], payload[invitationCoreBytes:]
	inv.Version = 1
	inv.ID = hex.EncodeToString(core[:32])
	inv.Token = base64.RawURLEncoding.EncodeToString(core[32:64])
	expires := binary.BigEndian.Uint32(core[64:])
	if expires == 0 {
		return Invitation{}, errors.New("invalid invitation expiry")
	}
	inv.Expires = time.Unix(int64(expires), 0).UTC()
	if len(footer) >= 6 {
		ip := netip.AddrFrom4([4]byte(footer[:4]))
		port := binary.BigEndian.Uint16(footer[4:6])
		if !ip.IsPrivate() || port == 0 {
			return Invitation{}, errors.New("invalid invitation LAN endpoint")
		}
		inv.LANEndpoint = netip.AddrPortFrom(ip, port).String()
		footer = footer[6:]
	}
	if len(footer) == 4 {
		ip := netip.AddrFrom4([4]byte(footer))
		if !invitationTailnet.Contains(ip) {
			return Invitation{}, errors.New("invalid invitation Tailscale endpoint")
		}
		inv.TailnetEndpoint = netip.AddrPortFrom(ip, 8731).String()
	}
	return inv, nil
}
