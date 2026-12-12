package observability

import (
	"fmt"
	"net/http"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

var latencyBuckets = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1.0, 2.5, 5.0, 10.0}

type histogram struct {
	mu      sync.Mutex
	buckets []uint64
	count   uint64
	sum     float64
}

func newHistogram() *histogram {
	return &histogram{
		buckets: make([]uint64, len(latencyBuckets)),
	}
}

func (h *histogram) Observe(seconds float64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.count++
	h.sum += seconds
	for i, bound := range latencyBuckets {
		if seconds <= bound {
			h.buckets[i]++
		}
	}
}

// Metrics collects Prometheus-compatible runtime metrics for WebHookLens.
type Metrics struct {
	mu                 sync.RWMutex
	httpRequests       map[string]uint64
	ingestResults      map[string]uint64
	deliveryResults    map[string]uint64
	ingestDuration     *histogram
	deliveryDuration   *histogram
	sseActive          atomic.Int64
	queueDepth         atomic.Int64
	retentionDeleted   atomic.Uint64
}

func NewMetrics() *Metrics {
	return &Metrics{
		httpRequests:     make(map[string]uint64),
		ingestResults:    make(map[string]uint64),
		deliveryResults:  make(map[string]uint64),
		ingestDuration:   newHistogram(),
		deliveryDuration: newHistogram(),
	}
}

func (m *Metrics) RecordHTTPRequest(method string, status int) {
	key := fmt.Sprintf(`method="%s",status="%d"`, method, status)
	m.mu.Lock()
	m.httpRequests[key]++
	m.mu.Unlock()
}

func (m *Metrics) RecordIngest(result string, d time.Duration) {
	m.mu.Lock()
	m.ingestResults[result]++
	m.mu.Unlock()
	if d > 0 {
		m.ingestDuration.Observe(d.Seconds())
	}
}

func (m *Metrics) RecordDelivery(status string, d time.Duration) {
	m.mu.Lock()
	m.deliveryResults[status]++
	m.mu.Unlock()
	if d > 0 {
		m.deliveryDuration.Observe(d.Seconds())
	}
}

func (m *Metrics) IncSSEConnections()         { m.sseActive.Add(1) }
func (m *Metrics) DecSSEConnections()         { m.sseActive.Add(-1) }
func (m *Metrics) SetQueueDepth(depth int64)  { m.queueDepth.Store(depth) }
func (m *Metrics) AddRetentionDeleted(n uint64) { m.retentionDeleted.Add(n) }

// Handler serves metrics in standard Prometheus text exposition format (0.0.4).
func (m *Metrics) Handler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		w.WriteHeader(http.StatusOK)

		m.mu.RLock()
		httpKeys := sortedKeys(m.httpRequests)
		ingestKeys := sortedKeys(m.ingestResults)
		deliveryKeys := sortedKeys(m.deliveryResults)

		fmt.Fprintln(w, "# HELP webhooklens_http_requests_total Total HTTP requests handled.")
		fmt.Fprintln(w, "# TYPE webhooklens_http_requests_total counter")
		for _, k := range httpKeys {
			fmt.Fprintf(w, "webhooklens_http_requests_total{%s} %d\n", k, m.httpRequests[k])
		}

		fmt.Fprintln(w, "# HELP webhooklens_ingest_total Total webhook ingestion attempts by outcome.")
		fmt.Fprintln(w, "# TYPE webhooklens_ingest_total counter")
		for _, k := range ingestKeys {
			fmt.Fprintf(w, "webhooklens_ingest_total{result=\"%s\"} %d\n", k, m.ingestResults[k])
		}

		fmt.Fprintln(w, "# HELP webhooklens_deliveries_total Total outbound webhook delivery outcomes.")
		fmt.Fprintln(w, "# TYPE webhooklens_deliveries_total counter")
		for _, k := range deliveryKeys {
			fmt.Fprintf(w, "webhooklens_deliveries_total{status=\"%s\"} %d\n", k, m.deliveryResults[k])
		}
		m.mu.RUnlock()

		writeHistogram(w, "webhooklens_ingest_duration_seconds", "Webhook ingestion latency in seconds.", m.ingestDuration)
		writeHistogram(w, "webhooklens_delivery_duration_seconds", "Outbound webhook forwarding latency in seconds.", m.deliveryDuration)

		fmt.Fprintln(w, "# HELP webhooklens_sse_active_connections Current number of open SSE connections.")
		fmt.Fprintln(w, "# TYPE webhooklens_sse_active_connections gauge")
		fmt.Fprintf(w, "webhooklens_sse_active_connections %d\n", m.sseActive.Load())

		fmt.Fprintln(w, "# HELP webhooklens_queue_depth Current pending events in the async publish queue.")
		fmt.Fprintln(w, "# TYPE webhooklens_queue_depth gauge")
		fmt.Fprintf(w, "webhooklens_queue_depth %d\n", m.queueDepth.Load())

		fmt.Fprintln(w, "# HELP webhooklens_retention_deleted_total Total expired webhook logs deleted by retention cleanup.")
		fmt.Fprintln(w, "# TYPE webhooklens_retention_deleted_total counter")
		fmt.Fprintf(w, "webhooklens_retention_deleted_total %d\n", m.retentionDeleted.Load())
	}
}

func writeHistogram(w http.ResponseWriter, name, help string, h *histogram) {
	h.mu.Lock()
	defer h.mu.Unlock()

	fmt.Fprintf(w, "# HELP %s %s\n", name, help)
	fmt.Fprintf(w, "# TYPE %s histogram\n", name)
	for i, bound := range latencyBuckets {
		fmt.Fprintf(w, "%s_bucket{le=\"%g\"} %d\n", name, bound, h.buckets[i])
	}
	fmt.Fprintf(w, "%s_bucket{le=\"+Inf\"} %d\n", name, h.count)
	fmt.Fprintf(w, "%s_sum %f\n", name, h.sum)
	fmt.Fprintf(w, "%s_count %d\n", name, h.count)
}

func sortedKeys(m map[string]uint64) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
