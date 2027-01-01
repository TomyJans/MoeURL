package oidc

import "context"

// IdentityUnlinkPort removes only the authenticated owner's selected binding.
type IdentityUnlinkPort interface {
	Unlink(ctx context.Context, cookieSessionID, expectedUserID, providerKey, currentPassword string) error
}
