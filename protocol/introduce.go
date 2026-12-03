package protocol

// IntroducePath lets a paired device that the owner trusted with it introduce another of its
// paired devices, so the two pair without a separate invitation.
const IntroducePath = "/v1/introduce"

// IntroducedPeer names the device being introduced. Its ID is its Covey key fingerprint, which
// the introducer verified when it paired with it.
type IntroducedPeer struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// IntroduceRequest asks the receiving device to pair with Peer on the introducer's word
// ("add") or to take that back ("remove", only for a device this introducer introduced).
type IntroduceRequest struct {
	Action string         `json:"action"`
	Peer   IntroducedPeer `json:"peer"`
	// Access is what the introducer asks the new device to be allowed on the receiver. The
	// receiver never gives more than the introducer holds there.
	Access []string `json:"access,omitempty"`
	// Group is the introducer's group for the device, a hint for the receiver's own groups.
	Group string `json:"group,omitempty"`
	// LAN and Tailnet are addresses the introducer knows for the device; they are only hints.
	LAN     string `json:"lan,omitempty"`
	Tailnet string `json:"tailnet,omitempty"`
}

// IntroduceResponse reports "introduced", "already" (paired before; nothing changed) or "removed".
type IntroduceResponse struct {
	Status string   `json:"status"`
	Access []string `json:"access,omitempty"`
}
