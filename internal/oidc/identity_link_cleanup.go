package oidc

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/TomyJan/MoeURL/internal/db/sqlc"
)

// RunIdentityLinkAttemptCleanup removes at most four fixed 500-row batches per maintenance cycle.
func (s *IdentityLinkService) RunIdentityLinkAttemptCleanup(ctx context.Context, interval time.Duration, logger *slog.Logger) {
	if logger == nil {
		logger = slog.Default()
	}
	if interval <= 0 {
		logger.ErrorContext(ctx, "oidc_identity_link_cleanup_failed", "category", "invalid_interval")
		return
	}
	run := func() {
		cycle, cancel := context.WithTimeout(ctx, loginAttemptCleanupCycleTimeout)
		defer cancel()
		if err := runIdentityLinkCleanupCycle(cycle, sqlc.New(s.database).DeleteExpiredOIDCIdentityLinkAttempts); err != nil && !errors.Is(err, context.Canceled) {
			logger.ErrorContext(ctx, "oidc_identity_link_cleanup_failed", "category", "database")
		}
	}
	if ctx.Err() != nil {
		return
	}
	run()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			run()
		}
	}
}
func runIdentityLinkCleanupCycle(ctx context.Context, cleanup func(context.Context) (int64, error)) error {
	for range 4 {
		count, err := cleanup(ctx)
		if err != nil {
			return err
		}
		if count < 500 {
			return nil
		}
	}
	return nil
}
