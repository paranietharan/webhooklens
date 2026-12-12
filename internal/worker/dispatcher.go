package worker

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"webhooklens/internal/cache"
	"webhooklens/internal/models"
	"webhooklens/internal/observability"
)

type PublishJob struct {
	EndpointID string
	Event      *models.WebhookEvent
}

// Pool asynchronously broadcasts captured webhook events to Redis Pub/Sub
// so live SSE fan-out never blocks HTTP 202 ingestion responses.
type Pool struct {
	cache       cache.Cache
	logger      *slog.Logger
	metrics     *observability.Metrics
	jobQueue    chan *PublishJob
	workerCount int
	wg          sync.WaitGroup
	stopped     bool
	mu          sync.Mutex
}

func NewPool(cache cache.Cache, workerCount, bufferSize int, logger *slog.Logger, metrics *observability.Metrics) *Pool {
	if logger == nil {
		logger = slog.Default()
	}
	return &Pool{
		cache:       cache,
		logger:      logger,
		metrics:     metrics,
		jobQueue:    make(chan *PublishJob, bufferSize),
		workerCount: workerCount,
	}
}

func (p *Pool) Start() {
	for i := 0; i < p.workerCount; i++ {
		p.wg.Add(1)
		go p.worker()
	}
	p.logger.Info("publish_worker_pool_started", "workers", p.workerCount, "buffer_size", cap(p.jobQueue))
}

func (p *Pool) Enqueue(job *PublishJob) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopped {
		return false
	}

	select {
	case p.jobQueue <- job:
		if p.metrics != nil {
			p.metrics.SetQueueDepth(int64(len(p.jobQueue)))
		}
		return true
	default:
		p.logger.Warn("publish_queue_full", "endpoint_id", job.EndpointID)
		return false
	}
}

func (p *Pool) worker() {
	defer p.wg.Done()

	for job := range p.jobQueue {
		if p.metrics != nil {
			p.metrics.SetQueueDepth(int64(len(p.jobQueue)))
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if err := p.cache.PublishWebhookEvent(ctx, job.EndpointID, job.Event); err != nil {
			p.logger.Error("redis_pubsub_publish_failed",
				"endpoint_id", job.EndpointID,
				"log_id", job.Event.ID,
				"error", err,
			)
		}
		cancel()
	}
}

func (p *Pool) Stop(ctx context.Context) error {
	p.mu.Lock()
	if p.stopped {
		p.mu.Unlock()
		return nil
	}
	p.stopped = true
	close(p.jobQueue)
	p.mu.Unlock()

	done := make(chan struct{})
	go func() {
		p.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		p.logger.Info("publish_worker_pool_stopped")
		return nil
	case <-ctx.Done():
		p.logger.Warn("publish_worker_pool_drain_timeout")
		return ctx.Err()
	}
}
