package server

import (
	"context"
	"log/slog"
	"time"

	"github.com/ellanetworks/smsc/internal/settings"
)

const (
	purgeInterval = time.Hour
	purgeBatch    = 1000
	purgePause    = 10 * time.Millisecond
)

type purgeStore interface {
	PurgeMessages(ctx context.Context, cutoff time.Time, limit int) (int, error)
	PurgeEmergencyTexts(ctx context.Context, cutoff time.Time, limit int) (int, error)
}

type purger struct {
	store    purgeStore
	settings func() settings.Settings
	interval time.Duration
	now      func() time.Time
	logger   *slog.Logger
}

func (p *purger) run(ctx context.Context) {
	ticker := time.NewTicker(p.interval)
	defer ticker.Stop()

	for {
		p.pass(ctx)

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (p *purger) pass(ctx context.Context) {
	retention := p.settings().Retention

	if !p.purge(ctx, "messages", p.now().Add(-retention.Messages), p.store.PurgeMessages) {
		return
	}

	if retention.EmergencyRecords > 0 {
		p.purge(ctx, "emergency text records", p.now().Add(-retention.EmergencyRecords), p.store.PurgeEmergencyTexts)
	}
}

func (p *purger) purge(ctx context.Context, what string, cutoff time.Time,
	purge func(ctx context.Context, cutoff time.Time, limit int) (int, error),
) bool {
	start := time.Now()
	purged := 0

	for {
		n, err := purge(ctx, cutoff, purgeBatch)
		purged += n

		if err != nil {
			if ctx.Err() == nil {
				p.logger.ErrorContext(ctx, "failed to purge "+what, slog.Int("count", purged), slog.Time("cutoff", cutoff),
					slog.Any("error", err))
			}

			return false
		}

		if n < purgeBatch {
			break
		}

		select {
		case <-ctx.Done():
			return false
		case <-time.After(purgePause):
		}
	}

	if purged > 0 {
		p.logger.InfoContext(ctx, "purged "+what, slog.Int("count", purged), slog.Time("cutoff", cutoff),
			slog.Duration("duration", time.Since(start)))
	}

	return true
}

const sessionCleanup = 10 * time.Minute

func cleanSessions(ctx context.Context, store interface {
	DeleteExpiredSessions(ctx context.Context, now time.Time) error
}, logger *slog.Logger,
) {
	ticker := time.NewTicker(sessionCleanup)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}

		if err := store.DeleteExpiredSessions(ctx, time.Now()); err != nil && ctx.Err() == nil {
			logger.WarnContext(ctx, "failed to delete expired sessions", slog.Any("error", err))
		}
	}
}
