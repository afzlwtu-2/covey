// Access changes that must work without the add-on they belong to, so an owner can always take a permission back.
package main

import (
	"context"
	"covey/internal/auth"
	"covey/internal/storage"
	"errors"
	"time"
)

func init() {
	addLocal(func(_ *cliFlags, s *storage.Store, _ *auth.Identity, a []string) error {
		if len(a) != 4 {
			return errors.New("action-revoke PEER_ID PRESET REQUEST_ID")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		request, err := s.RevokeAction(ctx, a[1], a[2], a[3])
		if err != nil {
			return err
		}
		if err := s.Audit(a[1], a[0], a[2]+":"+a[3]); err != nil {
			return err
		}
		return output(request)
	}, "action-revoke")
}
