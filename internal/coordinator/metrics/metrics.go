// Package metrics exposes Prometheus metrics for the coordinator.
package metrics

import (
	"crypto/subtle"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// durationBuckets cover sub-millisecond work up to slow database calls.
var durationBuckets = []float64{
	0.0005, 0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30,
}

// batchSizeBuckets cover the configured agent and ingest batch limits.
var batchSizeBuckets = []float64{1, 2, 5, 10, 25, 50, 100, 250, 500, 1000, 2500, 5000}

// PoolStat is a point-in-time snapshot of the PostgreSQL pool.
type PoolStat struct {
	Total    int32
	Idle     int32
	Acquired int32
	Max      int32
}

// Metrics holds all coordinator Prometheus instruments.
type Metrics struct {
	Registry *prometheus.Registry

	IngestBatches   *prometheus.CounterVec
	IngestEvents    *prometheus.CounterVec
	IngestBatchSize prometheus.Histogram
	IngestDuration  *prometheus.HistogramVec
	IngestErrors    *prometheus.CounterVec

	ClickHouseInsertDuration prometheus.Histogram
	ClickHouseInsertErrors   prometheus.Counter
	ClickHouseRowsInserted   *prometheus.CounterVec
	ClickHouseQueryDuration  *prometheus.HistogramVec
	ClickHouseQueryErrors    *prometheus.CounterVec
	ClickHouseQueryRows      *prometheus.CounterVec

	PostgresUp     prometheus.GaugeFunc
	ClickHouseUp   prometheus.GaugeFunc
	PostgresErrors *prometheus.CounterVec

	AgentsConnected       prometheus.Gauge
	AgentSessions         *prometheus.CounterVec
	AgentDisconnects      *prometheus.CounterVec
	AgentSessionOverflow  prometheus.Counter
	AgentHeartbeats       prometheus.Counter
	AgentPolicyAcks       *prometheus.CounterVec
	PolicyPushDuration    *prometheus.HistogramVec
	SnapshotBuildDuration *prometheus.HistogramVec

	LiveClients            *prometheus.GaugeVec
	LiveFramesSent         *prometheus.CounterVec
	LiveDroppedFrames      *prometheus.CounterVec
	LiveOverflowCloses     *prometheus.CounterVec
	LiveTicketsIssued      prometheus.Counter
	LiveEventsPublished    *prometheus.CounterVec
	LiveSubscriptionErrors *prometheus.CounterVec

	HTTPRequests        *prometheus.CounterVec
	HTTPRequestDuration *prometheus.HistogramVec
	HTTPAuthFailures    *prometheus.CounterVec

	ASNLookup             *prometheus.CounterVec
	ASNLookupDuration     prometheus.Histogram
	ASNCatalogPrefixes    prometheus.Gauge
	ASNCatalogASNs        prometheus.Gauge
	ASNCatalogRefresh     *prometheus.CounterVec
	ASNCatalogLastSuccess prometheus.Gauge

	Nodes                 *prometheus.GaugeVec
	NodeMaintenanceErrors prometheus.Counter

	poolMu    sync.RWMutex
	poolStats func() PoolStat

	probeMu         sync.RWMutex
	postgresProbe   func() bool
	clickhouseProbe func() bool
}

// New creates and registers the coordinator metrics.
func New(version string) *Metrics {
	reg := prometheus.NewRegistry()
	m := &Metrics{
		Registry: reg,
		IngestBatches: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "kurwall_coordinator_ingest_batches_total", Help: "Agent event batches handled by result.",
		}, []string{"result"}),
		IngestEvents: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "kurwall_coordinator_ingest_events_total", Help: "Persisted events by kind.",
		}, []string{"kind"}),
		IngestBatchSize: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name: "kurwall_coordinator_ingest_batch_size", Help: "Events per agent event batch.",
			Buckets: batchSizeBuckets,
		}),
		IngestDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "kurwall_coordinator_ingest_duration_seconds", Help: "Time spent handling an agent event batch.",
			Buckets: durationBuckets,
		}, []string{"result"}),
		IngestErrors: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "kurwall_coordinator_ingest_errors_total", Help: "Ingest failures by pipeline stage.",
		}, []string{"stage"}),

		ClickHouseInsertDuration: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name: "kurwall_coordinator_clickhouse_insert_duration_seconds", Help: "Time spent inserting an event batch into ClickHouse.",
			Buckets: durationBuckets,
		}),
		ClickHouseInsertErrors: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "kurwall_coordinator_clickhouse_insert_errors_total", Help: "Failed ClickHouse event batch inserts.",
		}),
		ClickHouseRowsInserted: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "kurwall_coordinator_clickhouse_rows_inserted_total", Help: "Rows inserted into ClickHouse by event kind.",
		}, []string{"kind"}),
		ClickHouseQueryDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "kurwall_coordinator_clickhouse_query_duration_seconds", Help: "Time spent querying ClickHouse by operation.",
			Buckets: durationBuckets,
		}, []string{"operation"}),
		ClickHouseQueryErrors: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "kurwall_coordinator_clickhouse_query_errors_total", Help: "Failed ClickHouse queries by operation.",
		}, []string{"operation"}),
		ClickHouseQueryRows: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "kurwall_coordinator_clickhouse_query_rows_total", Help: "Rows returned from ClickHouse by operation.",
		}, []string{"operation"}),

		PostgresErrors: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "kurwall_coordinator_postgres_errors_total", Help: "PostgreSQL event batch errors by operation.",
		}, []string{"operation"}),

		AgentsConnected: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "kurwall_coordinator_agents_connected", Help: "Agent gRPC sessions currently connected.",
		}),
		AgentSessions: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "kurwall_coordinator_agent_sessions_total", Help: "Accepted agent sessions by result.",
		}, []string{"result"}),
		AgentDisconnects: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "kurwall_coordinator_agent_disconnects_total", Help: "Agent session terminations by reason.",
		}, []string{"reason"}),
		AgentSessionOverflow: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "kurwall_coordinator_agent_session_overflow_total", Help: "Agent sessions closed because their send buffer overflowed.",
		}),
		AgentHeartbeats: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "kurwall_coordinator_agent_heartbeats_total", Help: "Agent heartbeats received.",
		}),
		AgentPolicyAcks: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "kurwall_coordinator_agent_policy_acks_total", Help: "Agent policy acknowledgements by result.",
		}, []string{"result"}),
		PolicyPushDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "kurwall_coordinator_policy_push_duration_seconds", Help: "Time spent building and enqueueing a policy push.",
			Buckets: durationBuckets,
		}, []string{"result"}),
		SnapshotBuildDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "kurwall_coordinator_snapshot_build_duration_seconds", Help: "Time spent building an agent policy snapshot.",
			Buckets: durationBuckets,
		}, []string{"result"}),

		LiveClients: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "kurwall_coordinator_live_clients", Help: "Dashboard WebSocket clients by stream kind.",
		}, []string{"kind"}),
		LiveFramesSent: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "kurwall_coordinator_live_frames_sent_total", Help: "Dashboard WebSocket data frames written by stream kind.",
		}, []string{"kind"}),
		LiveDroppedFrames: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "kurwall_coordinator_live_dropped_frames_total", Help: "Dashboard WebSocket frames dropped for slow clients by stream kind.",
		}, []string{"kind"}),
		LiveOverflowCloses: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "kurwall_coordinator_live_overflow_closes_total", Help: "Dashboard WebSocket clients closed for overflowing send buffers by stream kind.",
		}, []string{"kind"}),
		LiveTicketsIssued: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "kurwall_coordinator_live_tickets_issued_total", Help: "Dashboard WebSocket handshake tickets issued.",
		}),
		LiveEventsPublished: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "kurwall_coordinator_live_events_published_total", Help: "Live messages broadcast by message kind.",
		}, []string{"kind"}),
		LiveSubscriptionErrors: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "kurwall_coordinator_live_subscription_errors_total", Help: "Rejected dashboard WebSocket subscriptions by reason.",
		}, []string{"reason"}),

		HTTPRequests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "kurwall_coordinator_http_requests_total", Help: "HTTP requests by route, method and status.",
		}, []string{"route", "method", "status"}),
		HTTPRequestDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "kurwall_coordinator_http_request_duration_seconds", Help: "HTTP request duration by route and method.",
			Buckets: durationBuckets,
		}, []string{"route", "method"}),
		HTTPAuthFailures: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "kurwall_coordinator_http_auth_failures_total", Help: "HTTP authentication and authorization failures by reason.",
		}, []string{"reason"}),

		ASNLookup: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "kurwall_coordinator_asn_lookup_total", Help: "ASN cache lookups by result.",
		}, []string{"result"}),
		ASNLookupDuration: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name: "kurwall_coordinator_asn_lookup_duration_seconds", Help: "Time spent resolving an ASN.",
			Buckets: durationBuckets,
		}),
		ASNCatalogPrefixes: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "kurwall_coordinator_asn_catalog_prefixes", Help: "Prefix ranges in the loaded ASN catalog.",
		}),
		ASNCatalogASNs: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "kurwall_coordinator_asn_catalog_asns", Help: "Autonomous systems in the loaded ASN catalog.",
		}),
		ASNCatalogRefresh: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "kurwall_coordinator_asn_catalog_refresh_total", Help: "ASN catalog refresh attempts by result.",
		}, []string{"result"}),
		ASNCatalogLastSuccess: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "kurwall_coordinator_asn_catalog_last_success_timestamp_seconds", Help: "Unix time of the last successful ASN catalog load.",
		}),

		Nodes: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "kurwall_coordinator_nodes", Help: "Registered nodes by status.",
		}, []string{"status"}),
		NodeMaintenanceErrors: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "kurwall_coordinator_node_maintenance_errors_total", Help: "Node maintenance task errors.",
		}),
	}

	m.PostgresUp = prometheus.NewGaugeFunc(prometheus.GaugeOpts{
		Name: "kurwall_coordinator_postgres_up", Help: "1 when a scrape-time PostgreSQL ping succeeds.",
	}, func() float64 { return boolValue(m.postgresHealthy()) })
	m.ClickHouseUp = prometheus.NewGaugeFunc(prometheus.GaugeOpts{
		Name: "kurwall_coordinator_clickhouse_up", Help: "1 when a scrape-time ClickHouse health check succeeds.",
	}, func() float64 { return boolValue(m.clickhouseHealthy()) })

	reg.MustRegister(
		m.IngestBatches, m.IngestEvents, m.IngestBatchSize, m.IngestDuration, m.IngestErrors,
		m.ClickHouseInsertDuration, m.ClickHouseInsertErrors, m.ClickHouseRowsInserted,
		m.ClickHouseQueryDuration, m.ClickHouseQueryErrors, m.ClickHouseQueryRows,
		m.PostgresUp, m.ClickHouseUp, m.PostgresErrors,
		m.AgentsConnected, m.AgentSessions, m.AgentDisconnects, m.AgentSessionOverflow,
		m.AgentHeartbeats, m.AgentPolicyAcks, m.PolicyPushDuration, m.SnapshotBuildDuration,
		m.LiveClients, m.LiveFramesSent, m.LiveDroppedFrames, m.LiveOverflowCloses,
		m.LiveTicketsIssued, m.LiveEventsPublished, m.LiveSubscriptionErrors,
		m.HTTPRequests, m.HTTPRequestDuration, m.HTTPAuthFailures,
		m.ASNLookup, m.ASNLookupDuration, m.ASNCatalogPrefixes, m.ASNCatalogASNs,
		m.ASNCatalogRefresh, m.ASNCatalogLastSuccess,
		m.Nodes, m.NodeMaintenanceErrors,
	)
	reg.MustRegister(collectors.NewGoCollector())
	reg.MustRegister(collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))

	_ = reg.Register(prometheus.NewGaugeFunc(prometheus.GaugeOpts{
		Name: "kurwall_coordinator_build_info", Help: "Coordinator build information.",
		ConstLabels: prometheus.Labels{"version": version, "go_version": runtime.Version()},
	}, func() float64 { return 1 }))

	for _, state := range []struct {
		name string
		get  func(PoolStat) int32
	}{
		{"total", func(s PoolStat) int32 { return s.Total }},
		{"idle", func(s PoolStat) int32 { return s.Idle }},
		{"acquired", func(s PoolStat) int32 { return s.Acquired }},
		{"max", func(s PoolStat) int32 { return s.Max }},
	} {
		state := state
		_ = reg.Register(prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name: "kurwall_coordinator_postgres_pool_conns", Help: "PostgreSQL pool connections by state.",
			ConstLabels: prometheus.Labels{"state": state.name},
		}, func() float64 { return float64(state.get(m.poolStat())) }))
	}

	m.initializeLabels()
	return m
}

// initializeLabels materializes every bounded label value so scrapes expose
// zero-valued families before the first event arrives.
func (m *Metrics) initializeLabels() {
	for _, result := range []string{"accepted", "duplicate", "in_flight", "rejected"} {
		m.IngestBatches.WithLabelValues(result)
		m.IngestDuration.WithLabelValues(result)
	}
	for _, kind := range []string{"flow", "dns", "block", "xray"} {
		m.IngestEvents.WithLabelValues(kind)
		m.ClickHouseRowsInserted.WithLabelValues(kind)
	}
	for _, stage := range []string{"validation", "state_store", "event_store", "commit"} {
		m.IngestErrors.WithLabelValues(stage)
	}
	for _, operation := range []string{"flows", "dns", "blocks", "traffic", "stats"} {
		m.ClickHouseQueryDuration.WithLabelValues(operation)
		m.ClickHouseQueryErrors.WithLabelValues(operation)
		m.ClickHouseQueryRows.WithLabelValues(operation)
	}
	for _, operation := range []string{"claim", "commit", "release"} {
		m.PostgresErrors.WithLabelValues(operation)
	}
	for _, result := range []string{"new", "replaced"} {
		m.AgentSessions.WithLabelValues(result)
	}
	for _, reason := range []string{"stream_closed", "write_error", "error"} {
		m.AgentDisconnects.WithLabelValues(reason)
	}
	for _, result := range []string{"applied", "failed"} {
		m.AgentPolicyAcks.WithLabelValues(result)
	}
	for _, result := range []string{"ok", "error"} {
		m.PolicyPushDuration.WithLabelValues(result)
		m.SnapshotBuildDuration.WithLabelValues(result)
		m.ASNCatalogRefresh.WithLabelValues(result)
	}
	for _, kind := range []string{"legacy", "filtered"} {
		m.LiveClients.WithLabelValues(kind).Set(0)
		m.LiveFramesSent.WithLabelValues(kind)
		m.LiveDroppedFrames.WithLabelValues(kind)
		m.LiveOverflowCloses.WithLabelValues(kind)
	}
	for _, kind := range []string{"flow", "dns", "block", "node"} {
		m.LiveEventsPublished.WithLabelValues(kind)
	}
	for _, reason := range []string{"ticket", "filter", "origin"} {
		m.LiveSubscriptionErrors.WithLabelValues(reason)
	}
	for _, result := range []string{"hit", "cached", "error"} {
		m.ASNLookup.WithLabelValues(result)
	}
	for _, status := range []string{"online", "offline", "pending"} {
		m.Nodes.WithLabelValues(status).Set(0)
	}
	for _, reason := range []string{"missing", "invalid", "csrf", "forbidden"} {
		m.HTTPAuthFailures.WithLabelValues(reason)
	}
}

// SetPostgresPoolStats installs the lazy pgxpool.Stat lookup used at scrape time.
func (m *Metrics) SetPostgresPoolStats(fn func() PoolStat) {
	if m == nil {
		return
	}
	m.poolMu.Lock()
	m.poolStats = fn
	m.poolMu.Unlock()
}

func (m *Metrics) poolStat() PoolStat {
	if m == nil {
		return PoolStat{}
	}
	m.poolMu.RLock()
	fn := m.poolStats
	m.poolMu.RUnlock()
	if fn == nil {
		return PoolStat{}
	}
	return fn()
}

// ObserveIngest records the outcome, size and duration of one agent batch.
func (m *Metrics) ObserveIngest(result string, size int, duration time.Duration) {
	if m == nil {
		return
	}
	m.IngestBatches.WithLabelValues(result).Inc()
	m.IngestBatchSize.Observe(float64(size))
	m.IngestDuration.WithLabelValues(result).Observe(duration.Seconds())
}

// AddIngestEvents counts persisted events by kind.
func (m *Metrics) AddIngestEvents(kind string, count int) {
	if m == nil || count <= 0 {
		return
	}
	m.IngestEvents.WithLabelValues(kind).Add(float64(count))
}

// IncIngestError counts an ingest failure by pipeline stage.
func (m *Metrics) IncIngestError(stage string) {
	if m == nil {
		return
	}
	m.IngestErrors.WithLabelValues(stage).Inc()
}

// ObserveClickHouseInsert records one batch insert attempt.
func (m *Metrics) ObserveClickHouseInsert(duration time.Duration, err error) {
	if m == nil {
		return
	}
	m.ClickHouseInsertDuration.Observe(duration.Seconds())
	if err != nil {
		m.ClickHouseInsertErrors.Inc()
	}
}

// AddClickHouseRowsInserted counts rows written for one event kind.
func (m *Metrics) AddClickHouseRowsInserted(kind string, count int) {
	if m == nil || count <= 0 {
		return
	}
	m.ClickHouseRowsInserted.WithLabelValues(kind).Add(float64(count))
}

// ObserveClickHouseQuery records one query, its returned row count and outcome.
func (m *Metrics) ObserveClickHouseQuery(operation string, duration time.Duration, rows int, err error) {
	if m == nil {
		return
	}
	m.ClickHouseQueryDuration.WithLabelValues(operation).Observe(duration.Seconds())
	if err != nil {
		m.ClickHouseQueryErrors.WithLabelValues(operation).Inc()
		return
	}
	if rows > 0 {
		m.ClickHouseQueryRows.WithLabelValues(operation).Add(float64(rows))
	}
}

// SetPostgresProbe installs the scrape-time PostgreSQL health callback. The
// callback runs once per scrape and must return quickly.
func (m *Metrics) SetPostgresProbe(fn func() bool) {
	if m == nil {
		return
	}
	m.probeMu.Lock()
	m.postgresProbe = fn
	m.probeMu.Unlock()
}

// SetClickHouseProbe installs the scrape-time ClickHouse health callback. The
// callback runs once per scrape and must return quickly.
func (m *Metrics) SetClickHouseProbe(fn func() bool) {
	if m == nil {
		return
	}
	m.probeMu.Lock()
	m.clickhouseProbe = fn
	m.probeMu.Unlock()
}

func (m *Metrics) postgresHealthy() bool {
	return m.runProbe(true)
}

func (m *Metrics) clickhouseHealthy() bool {
	return m.runProbe(false)
}

func (m *Metrics) runProbe(postgres bool) bool {
	if m == nil {
		return false
	}
	m.probeMu.RLock()
	fn := m.postgresProbe
	if !postgres {
		fn = m.clickhouseProbe
	}
	m.probeMu.RUnlock()
	if fn == nil {
		return false
	}
	return fn()
}

func boolValue(v bool) float64 {
	if v {
		return 1
	}
	return 0
}

// IncPostgresError counts an event batch storage error by operation.
func (m *Metrics) IncPostgresError(operation string) {
	if m == nil {
		return
	}
	m.PostgresErrors.WithLabelValues(operation).Inc()
}

// SetAgentsConnected records the number of live agent sessions.
func (m *Metrics) SetAgentsConnected(n int) {
	if m == nil {
		return
	}
	m.AgentsConnected.Set(float64(n))
}

// IncAgentSession counts a new or replaced agent session.
func (m *Metrics) IncAgentSession(result string) {
	if m == nil {
		return
	}
	m.AgentSessions.WithLabelValues(result).Inc()
}

// IncAgentDisconnect counts a session termination by reason.
func (m *Metrics) IncAgentDisconnect(reason string) {
	if m == nil {
		return
	}
	m.AgentDisconnects.WithLabelValues(reason).Inc()
}

// IncAgentSessionOverflow counts a session closed for a full send buffer.
func (m *Metrics) IncAgentSessionOverflow() {
	if m == nil {
		return
	}
	m.AgentSessionOverflow.Inc()
}

// IncAgentHeartbeat counts one received agent heartbeat.
func (m *Metrics) IncAgentHeartbeat() {
	if m == nil {
		return
	}
	m.AgentHeartbeats.Inc()
}

// IncAgentPolicyAck counts a policy acknowledgement by result.
func (m *Metrics) IncAgentPolicyAck(result string) {
	if m == nil {
		return
	}
	m.AgentPolicyAcks.WithLabelValues(result).Inc()
}

// ObservePolicyPush records one policy push attempt.
func (m *Metrics) ObservePolicyPush(duration time.Duration, result string) {
	if m == nil {
		return
	}
	m.PolicyPushDuration.WithLabelValues(result).Observe(duration.Seconds())
}

// ObserveSnapshotBuild records one policy snapshot build.
func (m *Metrics) ObserveSnapshotBuild(duration time.Duration, result string) {
	if m == nil {
		return
	}
	m.SnapshotBuildDuration.WithLabelValues(result).Observe(duration.Seconds())
}

// SetLiveClients records the number of clients for one stream kind.
func (m *Metrics) SetLiveClients(kind string, n int) {
	if m == nil {
		return
	}
	m.LiveClients.WithLabelValues(kind).Set(float64(n))
}

// IncLiveFrameSent counts one data frame written to a dashboard client.
func (m *Metrics) IncLiveFrameSent(kind string) {
	if m == nil {
		return
	}
	m.LiveFramesSent.WithLabelValues(kind).Inc()
}

// IncLiveDroppedFrame counts one frame dropped for a slow client.
func (m *Metrics) IncLiveDroppedFrame(kind string) {
	if m == nil {
		return
	}
	m.LiveDroppedFrames.WithLabelValues(kind).Inc()
}

// IncLiveOverflowClose counts one client closed for an overflowing buffer.
func (m *Metrics) IncLiveOverflowClose(kind string) {
	if m == nil {
		return
	}
	m.LiveOverflowCloses.WithLabelValues(kind).Inc()
}

// IncLiveTicketIssued counts one issued WebSocket handshake ticket.
func (m *Metrics) IncLiveTicketIssued() {
	if m == nil {
		return
	}
	m.LiveTicketsIssued.Inc()
}

// AddLiveEventsPublished counts broadcast messages by message kind.
func (m *Metrics) AddLiveEventsPublished(kind string, count int) {
	if m == nil || count <= 0 {
		return
	}
	m.LiveEventsPublished.WithLabelValues(kind).Add(float64(count))
}

// IncLiveSubscriptionError counts a rejected subscription by reason.
func (m *Metrics) IncLiveSubscriptionError(reason string) {
	if m == nil {
		return
	}
	m.LiveSubscriptionErrors.WithLabelValues(reason).Inc()
}

// ObserveHTTP records one HTTP request. Empty routes become unmatched.
func (m *Metrics) ObserveHTTP(route, method string, status int, duration time.Duration) {
	if m == nil {
		return
	}
	if route == "" {
		route = "unmatched"
	}
	method = normalizeMethod(method)
	m.HTTPRequests.WithLabelValues(route, method, statusCode(status)).Inc()
	m.HTTPRequestDuration.WithLabelValues(route, method).Observe(duration.Seconds())
}

// IncHTTPAuthFailure counts an authentication or authorization failure.
func (m *Metrics) IncHTTPAuthFailure(reason string) {
	if m == nil {
		return
	}
	m.HTTPAuthFailures.WithLabelValues(reason).Inc()
}

// ObserveASNLookup records one ASN cache lookup and its duration.
func (m *Metrics) ObserveASNLookup(duration time.Duration, result string) {
	if m == nil {
		return
	}
	m.ASNLookup.WithLabelValues(result).Inc()
	m.ASNLookupDuration.Observe(duration.Seconds())
}

// SetASNCatalog records the size of the loaded catalog.
func (m *Metrics) SetASNCatalog(prefixes, asns int) {
	if m == nil {
		return
	}
	m.ASNCatalogPrefixes.Set(float64(prefixes))
	m.ASNCatalogASNs.Set(float64(asns))
}

// IncASNCatalogRefresh counts one catalog refresh attempt.
func (m *Metrics) IncASNCatalogRefresh(result string) {
	if m == nil {
		return
	}
	m.ASNCatalogRefresh.WithLabelValues(result).Inc()
}

// SetASNCatalogLastSuccess records the Unix time of the last successful load.
func (m *Metrics) SetASNCatalogLastSuccess(at time.Time) {
	if m == nil {
		return
	}
	m.ASNCatalogLastSuccess.Set(float64(at.Unix()))
}

// SetNodeCounts records node counts for the known status values.
func (m *Metrics) SetNodeCounts(counts map[string]int) {
	if m == nil {
		return
	}
	for _, status := range []string{"online", "offline", "pending"} {
		m.Nodes.WithLabelValues(status).Set(float64(counts[status]))
	}
}

// IncNodeMaintenanceError counts a failed node maintenance task.
func (m *Metrics) IncNodeMaintenanceError() {
	if m == nil {
		return
	}
	m.NodeMaintenanceErrors.Inc()
}

// Handler returns the metrics handler. When token is set, /metrics requires a
// constant-time matching bearer token.
func (m *Metrics) Handler(token string) http.Handler {
	mux := http.NewServeMux()
	handler := promhttp.HandlerFor(m.Registry, promhttp.HandlerOpts{})
	if token == "" {
		mux.Handle("/metrics", handler)
	} else {
		mux.Handle("/metrics", bearerAuth(token, handler))
	}
	return mux
}

func bearerAuth(token string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		presented, ok := bearerToken(r.Header.Get("Authorization"))
		if !ok || subtle.ConstantTimeCompare([]byte(presented), []byte(token)) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="kurwall-metrics"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func bearerToken(header string) (string, bool) {
	const prefix = "Bearer "
	if len(header) <= len(prefix) || !strings.EqualFold(header[:len(prefix)], prefix) {
		return "", false
	}
	return header[len(prefix):], true
}

func normalizeMethod(method string) string {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions:
		return method
	default:
		return "other"
	}
}

func statusCode(status int) string {
	if status <= 0 {
		return "unknown"
	}
	return strconv.Itoa(status)
}
