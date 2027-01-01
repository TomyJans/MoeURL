package oidc

import (
	"context"
	"errors"
	"time"
)

var (
	ErrIdentityLinkConflict         = errors.New("OIDC identity link conflict")
	ErrOIDCReauthenticationRequired = errors.New("recent OIDC authentication required")
)

// IdentityLinkProvider exposes only the current owner's binding status.
type IdentityLinkProvider struct {
	Key         string `json:"key"`
	DisplayName string `json:"displayName"`
	Available   bool   `json:"available"`
	Linked      bool   `json:"linked"`
}

// IdentityLinkList contains current credential capability and provider status.
type IdentityLinkList struct {
	CanUnlink                bool                   `json:"canUnlink"`
	CanLink                  bool                   `json:"canLink"`
	RequiresPassword         bool                   `json:"requiresPassword"`
	ReauthenticationRequired bool                   `json:"reauthenticationRequired"`
	Providers                []IdentityLinkProvider `json:"providers"`
}

// IdentityLinkStart is request-local cookie metadata and must never be serialized.
type IdentityLinkStart struct {
	AuthorizationURL  string    `json:"-"`
	ExpiresAt         time.Time `json:"-"`
	BrowserBinding    string    `json:"-"`
	BindingCookieName string    `json:"-"`
}

// IdentityLinkPort coordinates the authenticated account's independent binding flow.
type IdentityLinkPort interface {
	List(context.Context, string, string) (IdentityLinkList, error)
	Start(context.Context, string, string, string, string) (IdentityLinkStart, error)
	Callback(context.Context, string, string, string, string, string) error
}

// CurrentPasswordProver shares the application's existing password verification budget.
type CurrentPasswordProver interface {
	VerifyCurrentPassword(context.Context, string, string) (string, error)
}
