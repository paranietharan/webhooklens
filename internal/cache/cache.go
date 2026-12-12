package cache

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"webhooklens/internal/models"
)

var ErrCacheMiss = errors.New("cache miss")

type StreamTicket struct {
	UserID     uuid.UUID `json:"user_id"`
	EndpointID string    `json:"endpoint_id"`
}

type RateLimitResult struct {
	Allowed   bool
	Limit     int
	Remaining int
	ResetAt   time.Time
}

type Cache interface {
	GetEndpointConfig(ctx context.Context, endpointID string) (*models.EndpointConfig, error)
	SetEndpointConfig(ctx context.Context, endpointID string, cfg *models.EndpointConfig, ttl time.Duration) error
	InvalidateEndpointConfig(ctx context.Context, endpointID string) error
	CreateStreamTicket(ctx context.Context, ticket string, data *StreamTicket, ttl time.Duration) error
	ConsumeStreamTicket(ctx context.Context, ticket string) (*StreamTicket, error)
	AllowRateLimit(ctx context.Context, endpointID string, limit int, window time.Duration) (*RateLimitResult, error)
	ClaimIdempotencyKey(ctx context.Context, endpointID, key string, ttl time.Duration) (bool, error)
	ReleaseIdempotencyKey(ctx context.Context, endpointID, key string) error
	PublishWebhookEvent(ctx context.Context, endpointID string, event *models.WebhookEvent) error
	Subscribe(ctx context.Context, endpointID string) *redis.PubSub
	Ping(ctx context.Context) error
	Close() error
}

// slidingWindowScript atomically enforces a per-endpoint sliding-window rate limit in Redis.
var slidingWindowScript = redis.NewScript(`
local key = KEYS[1]
local now = tonumber(ARGV[1])
local window_ms = tonumber(ARGV[2])
local limit = tonumber(ARGV[3])
local member = ARGV[4]

redis.call("ZREMRANGEBYSCORE", key, 0, now - window_ms)
local count = redis.call("ZCARD", key)
if count >= limit then
	local oldest = redis.call("ZRANGE", key, 0, 0, "WITHSCORES")
	local reset_ms = now + window_ms
	if oldest[2] then
		reset_ms = tonumber(oldest[2]) + window_ms
	end
	return {0, 0, reset_ms}
end

redis.call("ZADD", key, now, member)
redis.call("PEXPIRE", key, window_ms)
return {1, limit - count - 1, now + window_ms}
`)

type RedisCache struct {
	client *redis.Client
}

func NewRedisCache(ctx context.Context, redisURL string) (*RedisCache, error) {
	opt, err := redis.ParseURL(redisURL)
	if err != nil {
		return nil, fmt.Errorf("invalid redis url: %w", err)
	}

	client := redis.NewClient(opt)

	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	if err := client.Ping(pingCtx).Err(); err != nil {
		client.Close()
		return nil, fmt.Errorf("failed to ping redis: %w", err)
	}

	return &RedisCache{client: client}, nil
}

func endpointKey(endpointID string) string {
	return fmt.Sprintf("endpoint:config:%s", endpointID)
}

func streamTicketKey(ticket string) string {
	return fmt.Sprintf("stream:ticket:%s", ticket)
}

func rateLimitKey(endpointID string) string {
	return fmt.Sprintf("ratelimit:endpoint:%s", endpointID)
}

func idempotencyKey(endpointID, key string) string {
	return fmt.Sprintf("idempotency:%s:%s", endpointID, key)
}

func pubSubChannel(endpointID string) string {
	return fmt.Sprintf("endpoint:%s", endpointID)
}

func (r *RedisCache) GetEndpointConfig(ctx context.Context, endpointID string) (*models.EndpointConfig, error) {
	data, err := r.client.Get(ctx, endpointKey(endpointID)).Bytes()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return nil, ErrCacheMiss
		}
		return nil, err
	}

	var cfg models.EndpointConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func (r *RedisCache) SetEndpointConfig(ctx context.Context, endpointID string, cfg *models.EndpointConfig, ttl time.Duration) error {
	data, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	return r.client.Set(ctx, endpointKey(endpointID), data, ttl).Err()
}

func (r *RedisCache) InvalidateEndpointConfig(ctx context.Context, endpointID string) error {
	return r.client.Del(ctx, endpointKey(endpointID)).Err()
}

func (r *RedisCache) CreateStreamTicket(ctx context.Context, ticket string, data *StreamTicket, ttl time.Duration) error {
	payload, err := json.Marshal(data)
	if err != nil {
		return err
	}
	return r.client.Set(ctx, streamTicketKey(ticket), payload, ttl).Err()
}

func (r *RedisCache) ConsumeStreamTicket(ctx context.Context, ticket string) (*StreamTicket, error) {
	raw, err := r.client.GetDel(ctx, streamTicketKey(ticket)).Bytes()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return nil, ErrCacheMiss
		}
		return nil, err
	}

	var data StreamTicket
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, err
	}
	return &data, nil
}

func (r *RedisCache) AllowRateLimit(ctx context.Context, endpointID string, limit int, window time.Duration) (*RateLimitResult, error) {
	if limit <= 0 {
		return &RateLimitResult{Allowed: true, Limit: 0, Remaining: 0, ResetAt: time.Now().Add(window)}, nil
	}

	nowMs := time.Now().UnixMilli()
	member := fmt.Sprintf("%d-%s", nowMs, uuid.NewString())
	res, err := slidingWindowScript.Run(ctx, r.client, []string{rateLimitKey(endpointID)}, nowMs, window.Milliseconds(), limit, member).Int64Slice()
	if err != nil {
		return nil, err
	}
	if len(res) != 3 {
		return nil, errors.New("unexpected rate limit script response")
	}

	return &RateLimitResult{
		Allowed:   res[0] == 1,
		Limit:     limit,
		Remaining: int(res[1]),
		ResetAt:   time.UnixMilli(res[2]),
	}, nil
}

// ClaimIdempotencyKey atomically claims an idempotency key for an endpoint.
// It returns true if this is the first time the key was seen within ttl, and false if duplicate.
func (r *RedisCache) ClaimIdempotencyKey(ctx context.Context, endpointID, key string, ttl time.Duration) (bool, error) {
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}
	return r.client.SetNX(ctx, idempotencyKey(endpointID, key), "1", ttl).Result()
}

// ReleaseIdempotencyKey removes a claimed idempotency key (e.g. if DB persistence fails).
func (r *RedisCache) ReleaseIdempotencyKey(ctx context.Context, endpointID, key string) error {
	return r.client.Del(ctx, idempotencyKey(endpointID, key)).Err()
}

func (r *RedisCache) PublishWebhookEvent(ctx context.Context, endpointID string, event *models.WebhookEvent) error {
	data, err := json.Marshal(event)
	if err != nil {
		return err
	}
	return r.client.Publish(ctx, pubSubChannel(endpointID), data).Err()
}

func (r *RedisCache) Subscribe(ctx context.Context, endpointID string) *redis.PubSub {
	return r.client.Subscribe(ctx, pubSubChannel(endpointID))
}

func (r *RedisCache) Ping(ctx context.Context) error {
	return r.client.Ping(ctx).Err()
}

func (r *RedisCache) Close() error {
	return r.client.Close()
}
