//go:build r1_legacy_red

package oidc

import (
	"errors"
	"testing"
	"time"

	"github.com/TomyJan/MoeURL/internal/auth"
)

// This opt-in negative control must FAIL against the historical two-commit
// sequence. It is excluded from normal gates and remains unrun locally.
func TestOIDCLoginLegacyWindowMustRejectEscapedSession(t *testing.T) {
	pool, session := r1LegacyWindowSession(t)
	if _, err := auth.NewSessionService(pool, time.Hour).Resolve(t.Context(), session.ID); !errors.Is(err, auth.ErrInvalidSession) {
		t.Fatalf("RED: legacy callback created a valid owner session after unlink: %v", err)
	}
}
