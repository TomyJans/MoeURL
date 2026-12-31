package oidc

import (
	"strings"
	"testing"

	"github.com/TomyJan/MoeURL/internal/auth"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestIdentityUnlinkRejectsMalformedInputBeforeDependencies(t *testing.T) {
	owner := "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	for _, tc := range []struct {
		name, session, owner, provider, password string
		want                                     error
	}{
		{"missing session", "", owner, "company", "password", auth.ErrInvalidSession},
		{"noncanonical owner", "session", strings.ToUpper(owner), "company", "password", ErrInvalidInput},
		{"nil owner", "session", uuid.Nil.String(), "company", "password", ErrInvalidInput},
		{"invalid owner", "session", "invalid", "company", "password", ErrInvalidInput},
		{"missing provider", "session", owner, "", "password", ErrInvalidInput},
		{"empty password", "session", owner, "company", "", auth.ErrInvalidPasswordInput},
		{"oversize password", "session", owner, "company", strings.Repeat("a", 4097), auth.ErrInvalidPasswordInput},
		{"invalid UTF8", "session", owner, "company", string([]byte{0xff}), auth.ErrInvalidPasswordInput},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.ErrorIs(t, (&IdentityUnlinkService{}).Unlink(t.Context(), tc.session, tc.owner, tc.provider, tc.password), tc.want)
		})
	}
}

func TestIdentityUnlinkMissingDependenciesFailClosed(t *testing.T) {
	require.ErrorIs(t, NewIdentityUnlinkService(nil, nil, nil).Unlink(t.Context(), "session", uuid.NewString(), "company", "password"), ErrRuntimeUnavailable)
}
