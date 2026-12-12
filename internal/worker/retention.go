package worker

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"webhooklens/internal/observability"
	"webhooklens/internal/store"
)

// RetentionCleaner periodically prunes expired webhook_logs according to each
// endpoint's configured retention_days.
type RetentionCleaner struct {
	store     store.Store
	logger    *slog.Logger
	metrics   *observability.Metrics
	interval  time.Duration
	batchSize int
	wg        sync.WaitGroup
}

func NewRetentionCleaner(store store.Store, interval time.Duration, batchSize int, logger *slog.Logger, metrics *observability.Metrics) *RetentionCleaner {
	if interval <= 0 {
		interval = 1 * time.Hour
	}
	if batchSize <= 0 {
		batchSize = 1000
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &RetentionCleaner{
		store:     store,
		logger:    logger,
		metrics:   metrics,
		interval:  interval,
		batchSize: batchSize,
	}
}

func (r *RetentionCleaner) Start(ctx context.Context) {
	r.wg.Add(1)
	go r.run(ctx)
	r.logger.Info("retention_cleaner_started", "interval_minutes", int(r.interval.Minutes()), "batch_size", r.batchSize)
}

func (r *RetentionCleaner) Wait() {
	r.wg.Wait()
	r.logger.Info("retention_cleaner_stopped")
}

func (r *RetentionCleaner) run(ctx context.Context) {
	defer r.wg.Done()

	ticker := time.NewTicker(r.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.sweep(ctx)
		}
	}
}

func (r *RetentionCleaner) sweep(ctx context.Context) {
	var totalDeleted int64
	for i := 0; i < 10; i++ { // cap batches per tick to avoid long lock pressure
		if ctx.Err() != nil {
			return
		}
		deleted, err := r.store.WebhookLogs().DeleteExpiredLogs(ctx, r.batchSize)
		if err != nil {
			r.logger.Error("retention_cleanup_failed", "error", err)
			return
		}
		totalDeleted += deleted
		if deleted < int64(r.batchSize) {
			break
		}
	}

	if totalDeleted > 0 {
		if r.metrics != nil {
			r.metrics.AddRetentionDeleted(uint64(totalDeleted))
		}
		r.logger.Info("retention_cleanup_completed", "deleted_logs", totalDeleted)
	}
}
