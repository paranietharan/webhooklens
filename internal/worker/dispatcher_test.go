package worker

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"webhooklens/internal/cache"
	"webhooklens/internal/models"
)

type stubCache struct {
	published atomic.Int64
}

func (s *stubCache) GetEndpointConfig(context.Context, string) (*models.EndpointConfig, error) {
	return nil, cache.ErrCacheMiss
}
func (s *stubCache) SetEndpointConfig(context.Context, string, *models.EndpointConfig, time.Duration) error {
	return nil
}
func (s *stubCache) InvalidateEndpointConfig(context.Context, string) error { return nil }
func (s *stubCache) CreateStreamTicket(context.Context, string, *cache.StreamTicket, time.Duration) error {
	return nil
}
func (s *stubCache) ConsumeStreamTicket(context.Context, string) (*cache.StreamTicket, error) {
	return nil, cache.ErrCacheMiss
}
func (s *stubCache) AllowRateLimit(context.Context, string, int, time.Duration) (*cache.RateLimitResult, error) {
	return &cache.RateLimitResult{Allowed: true}, nil
}
func (s *stubCache) ClaimIdempotencyKey(context.Context, string, string, time.Duration) (bool, error) {
	return true, nil
}
func (s *stubCache) ReleaseIdempotencyKey(context.Context, string, string) error { return nil }
func (s *stubCache) PublishWebhookEvent(context.Context, string, *models.WebhookEvent) error {
	s.published.Add(1)
	return nil
}
func (s *stubCache) Subscribe(context.Context, string) *redis.PubSub { return nil }
func (s *stubCache) Ping(context.Context) error                      { return nil }
func (s *stubCache) Close() error                                    { return nil }

func TestPoolGracefulDrain(t *testing.T) {
	sc := &stubCache{}
	pool := NewPool(sc, 4, 64, nil, nil)
	pool.Start()

	const total = 25
	for i := 0; i < total; i++ {
		ok := pool.Enqueue(&PublishJob{
			EndpointID: "ep_123",
			Event:      &models.WebhookEvent{ID: uuid.New(), EndpointID: "ep_123"},
		})
		if !ok {
			t.Fatalf("expected Enqueue %d to succeed", i)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := pool.Stop(ctx); err != nil {
		t.Fatalf("Stop() returned error: %v", err)
	}

	if got := sc.published.Load(); got != total {
		t.Fatalf("published = %d, want %d", got, total)
	}

	// Enqueue after stop must return false
	if pool.Enqueue(&PublishJob{EndpointID: "ep_123", Event: &models.WebhookEvent{ID: uuid.New()}}) {
		t.Fatal("expected Enqueue after Stop to return false")
	}
}

func TestComputeBackoffWithJitter(t *testing.T) {
	for attempt := 1; attempt <= 10; attempt++ {
		d := computeBackoffWithJitter(attempt)
		if d <= 0 {
			t.Fatalf("attempt %d produced non-positive backoff: %v", attempt, d)
		}
		if d > maxBackoffDuration+maxBackoffDuration/4 {
			t.Fatalf("attempt %d exceeded max backoff bound: %v", attempt, d)
		}
	}
}
