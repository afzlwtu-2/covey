// The folder sync controller as the peer server sees it.
package server

import (
	"context"
	"covey/protocol"
)

// SyncManager handles a paired device's folder sync request (synccontrol.Manager).
type SyncManager interface {
	Handle(ctx context.Context, peer string, request protocol.SyncControl) (any, error)
	// StopOwnedJobs ends the syncs this device started ("" for all).
	StopOwnedJobs(group string) (int, error)
}
