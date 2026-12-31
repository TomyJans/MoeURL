package oidc

import (
	"context"

	"github.com/TomyJan/MoeURL/internal/auth"
	appdb "github.com/TomyJan/MoeURL/internal/db"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type transactionalSessionCreator interface {
	CreateIn(context.Context, pgx.Tx, string) (auth.Session, error)
}

// DatabaseLoginCommitter commits identity resolution and its session together.
type DatabaseLoginCommitter struct {
	resolver *DatabaseIdentityResolver
	sessions transactionalSessionCreator
}

// NewDatabaseLoginCommitter reuses the application's session token source and lifetime.
func NewDatabaseLoginCommitter(pool *pgxpool.Pool, sessions *auth.SessionService) *DatabaseLoginCommitter {
	if sessions == nil {
		return &DatabaseLoginCommitter{resolver: NewDatabaseIdentityResolver(pool)}
	}
	return &DatabaseLoginCommitter{resolver: NewDatabaseIdentityResolver(pool), sessions: sessions}
}

// CommitLogin retains Provider, identity and user locks until the session is committed.
func (c *DatabaseLoginCommitter) CommitLogin(ctx context.Context, provider RuntimeProvider, claims IdentityClaims) (auth.Session, error) {
	if c == nil || c.resolver == nil || c.resolver.pool == nil || c.sessions == nil {
		return auth.Session{}, ErrLoginFailed
	}
	var session auth.Session
	err := appdb.WithAuditTx(ctx, c.resolver.pool, "", func(tx pgx.Tx) error {
		user, err := c.resolver.resolveIn(ctx, tx, provider, claims)
		if err != nil {
			return err
		}
		session, err = c.sessions.CreateIn(ctx, tx, user.ID)
		return err
	})
	if err != nil {
		return auth.Session{}, err
	}
	return session, nil
}

var _ LoginCommitter = (*DatabaseLoginCommitter)(nil)
