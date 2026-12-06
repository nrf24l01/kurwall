package metrics

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"
)

func gather(t *testing.T, m *Metrics) map[string]*dto.MetricFamily {
	t.Helper()
	families, err := m.Registry.Gather()
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	out := make(map[string]*dto.MetricFamily, len(families))
	for _, family := range families {
		out[family.GetName()] = family
	}
	return out
}

func TestRegistryExposesDocumentedCatalog(t *testing.T) {
	m := New("test-version")
	// HTTP families only materialize after the first observation.
	m.ObserveHTTP("/api/v1/nodes/:id", http.MethodGet, http.StatusOK, time.Millisecond)
	families := gather(t, m)

	expected := map[string]struct {
		kind   dto.MetricType
		labels []string
	}{
		"kurwall_coordinator_build_info":                                 {dto.MetricType_GAUGE, []string{"go_version", "version"}},
		"kurwall_coordinator_ingest_batches_total":                       {dto.MetricType_COUNTER, []string{"result"}},
		"kurwall_coordinator_ingest_events_total":                        {dto.MetricType_COUNTER, []string{"kind"}},
		"kurwall_coordinator_ingest_batch_size":                          {dto.MetricType_HISTOGRAM, nil},
		"kurwall_coordinator_ingest_duration_seconds":                    {dto.MetricType_HISTOGRAM, []string{"result"}},
		"kurwall_coordinator_ingest_errors_total":                        {dto.MetricType_COUNTER, []string{"stage"}},
		"kurwall_coordinator_clickhouse_insert_duration_seconds":         {dto.MetricType_HISTOGRAM, nil},
		"kurwall_coordinator_clickhouse_insert_errors_total":             {dto.MetricType_COUNTER, nil},
		"kurwall_coordinator_clickhouse_rows_inserted_total":             {dto.MetricType_COUNTER, []string{"kind"}},
		"kurwall_coordinator_clickhouse_query_duration_seconds":          {dto.MetricType_HISTOGRAM, []string{"operation"}},
		"kurwall_coordinator_clickhouse_query_errors_total":              {dto.MetricType_COUNTER, []string{"operation"}},
		"kurwall_coordinator_clickhouse_query_rows_total":                {dto.MetricType_COUNTER, []string{"operation"}},
		"kurwall_coordinator_postgres_up":                                {dto.MetricType_GAUGE, nil},
		"kurwall_coordinator_clickhouse_up":                              {dto.MetricType_GAUGE, nil},
		"kurwall_coordinator_postgres_pool_conns":                        {dto.MetricType_GAUGE, []string{"state"}},
		"kurwall_coordinator_postgres_errors_total":                      {dto.MetricType_COUNTER, []string{"operation"}},
		"kurwall_coordinator_agents_connected":                           {dto.MetricType_GAUGE, nil},
		"kurwall_coordinator_agent_sessions_total":                       {dto.MetricType_COUNTER, []string{"result"}},
		"kurwall_coordinator_agent_disconnects_total":                    {dto.MetricType_COUNTER, []string{"reason"}},
		"kurwall_coordinator_agent_session_overflow_total":               {dto.MetricType_COUNTER, nil},
		"kurwall_coordinator_agent_heartbeats_total":                     {dto.MetricType_COUNTER, nil},
		"kurwall_coordinator_agent_policy_acks_total":                    {dto.MetricType_COUNTER, []string{"result"}},
		"kurwall_coordinator_policy_push_duration_seconds":               {dto.MetricType_HISTOGRAM, []string{"result"}},
		"kurwall_coordinator_snapshot_build_duration_seconds":            {dto.MetricType_HISTOGRAM, []string{"result"}},
		"kurwall_coordinator_live_clients":                               {dto.MetricType_GAUGE, []string{"kind"}},
		"kurwall_coordinator_live_frames_sent_total":                     {dto.MetricType_COUNTER, []string{"kind"}},
		"kurwall_coordinator_live_dropped_frames_total":                  {dto.MetricType_COUNTER, []string{"kind"}},
		"kurwall_coordinator_live_overflow_closes_total":                 {dto.MetricType_COUNTER, []string{"kind"}},
		"kurwall_coordinator_live_tickets_issued_total":                  {dto.MetricType_COUNTER, nil},
		"kurwall_coordinator_live_events_published_total":                {dto.MetricType_COUNTER, []string{"kind"}},
		"kurwall_coordinator_live_subscription_errors_total":             {dto.MetricType_COUNTER, []string{"reason"}},
		"kurwall_coordinator_http_requests_total":                        {dto.MetricType_COUNTER, []string{"method", "route", "status"}},
		"kurwall_coordinator_http_request_duration_seconds":              {dto.MetricType_HISTOGRAM, []string{"method", "route"}},
		"kurwall_coordinator_http_auth_failures_total":                   {dto.MetricType_COUNTER, []string{"reason"}},
		"kurwall_coordinator_asn_lookup_total":                           {dto.MetricType_COUNTER, []string{"result"}},
		"kurwall_coordinator_asn_lookup_duration_seconds":                {dto.MetricType_HISTOGRAM, nil},
		"kurwall_coordinator_asn_catalog_prefixes":                       {dto.MetricType_GAUGE, nil},
		"kurwall_coordinator_asn_catalog_asns":                           {dto.MetricType_GAUGE, nil},
		"kurwall_coordinator_asn_catalog_refresh_total":                  {dto.MetricType_COUNTER, []string{"result"}},
		"kurwall_coordinator_asn_catalog_last_success_timestamp_seconds": {dto.MetricType_GAUGE, nil},
		"kurwall_coordinator_nodes":                                      {dto.MetricType_GAUGE, []string{"status"}},
		"kurwall_coordinator_node_maintenance_errors_total":              {dto.MetricType_COUNTER, nil},
	}

	for name, want := range expected {
		family, ok := families[name]
		if !ok {
			t.Errorf("missing metric family %s", name)
			continue
		}
		if family.GetType() != want.kind {
			t.Errorf("%s type = %s, want %s", name, family.GetType(), want.kind)
		}
		got := familyLabels(family)
		sort.Strings(got)
		sortedWant := append([]string(nil), want.labels...)
		sort.Strings(sortedWant)
		if !slices.Equal(got, sortedWant) {
			t.Errorf("%s labels = %v, want %v", name, got, sortedWant)
		}
	}
	if _, ok := families["go_goroutines"]; !ok {
		t.Error("missing Go collector family go_goroutines")
	}
	if _, ok := families["process_start_time_seconds"]; !ok {
		t.Error("missing process collector family process_start_time_seconds")
	}
}

func TestCardinalityGuard(t *testing.T) {
	m := New("test")
	m.ObserveHTTP("/api/v1/nodes/:id", http.MethodGet, http.StatusNotFound, time.Millisecond)
	families := gather(t, m)
	forbidden := map[string]bool{"node_id": true, "event_id": true, "batch_id": true, "ip": true, "domain": true, "user": true}
	for name, family := range families {
		for _, label := range familyLabels(family) {
			if forbidden[label] {
				t.Errorf("%s has forbidden high-cardinality label %q", name, label)
			}
		}
	}
}

func TestNotFoundRouteUsesUnmatched(t *testing.T) {
	m := New("test")
	m.ObserveHTTP("", http.MethodGet, http.StatusNotFound, time.Millisecond)
	if got := counterValue(t, m.HTTPRequests.WithLabelValues("unmatched", http.MethodGet, "404")); got != 1 {
		t.Fatalf("unmatched 404 count = %v, want 1", got)
	}
}

func TestClickHouseRecording(t *testing.T) {
	m := New("test")
	m.ObserveClickHouseInsert(time.Millisecond, nil)
	m.ObserveClickHouseInsert(time.Millisecond, errors.New("boom"))
	m.AddClickHouseRowsInserted("flow", 3)
	m.ObserveClickHouseQuery("flows", time.Millisecond, 2, nil)
	m.ObserveClickHouseQuery("dns", time.Millisecond, 0, errors.New("boom"))

	if got := counterValue(t, m.ClickHouseInsertErrors); got != 1 {
		t.Fatalf("insert errors = %v, want 1", got)
	}
	if got := counterValue(t, m.ClickHouseRowsInserted.WithLabelValues("flow")); got != 3 {
		t.Fatalf("inserted flow rows = %v, want 3", got)
	}
	if got := counterValue(t, m.ClickHouseQueryRows.WithLabelValues("flows")); got != 2 {
		t.Fatalf("queried flow rows = %v, want 2", got)
	}
	if got := counterValue(t, m.ClickHouseQueryErrors.WithLabelValues("dns")); got != 1 {
		t.Fatalf("dns query errors = %v, want 1", got)
	}
	if got := counterValue(t, m.ClickHouseQueryRows.WithLabelValues("dns")); got != 0 {
		t.Fatalf("dns query rows = %v, want 0", got)
	}
}

func TestPostgresPoolStatsAreLazy(t *testing.T) {
	m := New("test")
	calls := 0
	m.SetPostgresPoolStats(func() PoolStat {
		calls++
		return PoolStat{Total: 7, Idle: 3, Acquired: 4, Max: 10}
	})
	if calls != 0 {
		t.Fatalf("pool callback ran before scrape: %d calls", calls)
	}
	families := gather(t, m)
	family := families["kurwall_coordinator_postgres_pool_conns"]
	if family == nil {
		t.Fatal("missing postgres pool family")
	}
	got := map[string]float64{}
	for _, metric := range family.GetMetric() {
		for _, label := range metric.GetLabel() {
			if label.GetName() == "state" {
				got[label.GetValue()] = metric.GetGauge().GetValue()
			}
		}
	}
	want := map[string]float64{"total": 7, "idle": 3, "acquired": 4, "max": 10}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("pool gauges = %v, want %v", got, want)
	}
	if calls != len(want) {
		t.Fatalf("pool callback calls = %d, want %d (one per state)", calls, len(want))
	}
}

func TestHealthProbesRunAtScrapeTime(t *testing.T) {
	m := New("test")
	postgresCalls, clickhouseCalls := 0, 0
	postgresUp, clickhouseUp := true, true
	m.SetPostgresProbe(func() bool { postgresCalls++; return postgresUp })
	m.SetClickHouseProbe(func() bool { clickhouseCalls++; return clickhouseUp })

	if postgresCalls != 0 || clickhouseCalls != 0 {
		t.Fatalf("probes ran before scrape: postgres=%d clickhouse=%d", postgresCalls, clickhouseCalls)
	}

	families := gather(t, m)
	if got := gaugeValue(t, families["kurwall_coordinator_postgres_up"]); got != 1 {
		t.Fatalf("postgres_up = %v, want 1", got)
	}
	if got := gaugeValue(t, families["kurwall_coordinator_clickhouse_up"]); got != 1 {
		t.Fatalf("clickhouse_up = %v, want 1", got)
	}
	if postgresCalls != 1 || clickhouseCalls != 1 {
		t.Fatalf("probe calls after scrape: postgres=%d clickhouse=%d, want 1 each", postgresCalls, clickhouseCalls)
	}

	postgresUp = false
	clickhouseUp = false
	families = gather(t, m)
	if got := gaugeValue(t, families["kurwall_coordinator_postgres_up"]); got != 0 {
		t.Fatalf("postgres_up after failure = %v, want 0", got)
	}
	if got := gaugeValue(t, families["kurwall_coordinator_clickhouse_up"]); got != 0 {
		t.Fatalf("clickhouse_up after failure = %v, want 0", got)
	}
	if postgresCalls != 2 || clickhouseCalls != 2 {
		t.Fatalf("probe calls after second scrape: postgres=%d clickhouse=%d, want 2 each", postgresCalls, clickhouseCalls)
	}
}

func TestHealthProbesDefaultToZeroWithoutCallback(t *testing.T) {
	m := New("test")
	families := gather(t, m)
	if got := gaugeValue(t, families["kurwall_coordinator_postgres_up"]); got != 0 {
		t.Fatalf("postgres_up = %v, want 0 without probe", got)
	}
	if got := gaugeValue(t, families["kurwall_coordinator_clickhouse_up"]); got != 0 {
		t.Fatalf("clickhouse_up = %v, want 0 without probe", got)
	}
}

func TestHandlerBearerToken(t *testing.T) {
	m := New("test")
	server := httptest.NewServer(m.Handler("secret-token"))
	defer server.Close()

	cases := []struct {
		name   string
		header string
		want   int
	}{
		{"missing", "", http.StatusUnauthorized},
		{"wrong", "Bearer nope", http.StatusUnauthorized},
		{"wrong scheme", "Token secret-token", http.StatusUnauthorized},
		{"valid", "Bearer secret-token", http.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodGet, server.URL+"/metrics", nil)
			if err != nil {
				t.Fatal(err)
			}
			if tc.header != "" {
				req.Header.Set("Authorization", tc.header)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != tc.want {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tc.want)
			}
		})
	}
}

func TestHandlerWithoutTokenIsOpen(t *testing.T) {
	m := New("test")
	server := httptest.NewServer(m.Handler(""))
	defer server.Close()
	resp, err := http.Get(server.URL + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
}

func TestNilMetricsAreSafe(t *testing.T) {
	var m *Metrics
	m.SetPostgresPoolStats(func() PoolStat { return PoolStat{} })
	m.SetPostgresProbe(nil)
	m.SetClickHouseProbe(nil)
	m.IncPostgresError("claim")
	m.ObserveIngest("accepted", 1, time.Millisecond)
	m.AddIngestEvents("flow", 1)
	m.IncIngestError("validation")
	m.ObserveClickHouseInsert(time.Millisecond, nil)
	m.AddClickHouseRowsInserted("flow", 1)
	m.ObserveClickHouseQuery("flows", time.Millisecond, 1, nil)
	m.SetAgentsConnected(1)
	m.IncAgentSession("new")
	m.IncAgentDisconnect("stream_closed")
	m.IncAgentSessionOverflow()
	m.IncAgentHeartbeat()
	m.IncAgentPolicyAck("applied")
	m.ObservePolicyPush(time.Millisecond, "ok")
	m.ObserveSnapshotBuild(time.Millisecond, "ok")
	m.SetLiveClients("legacy", 1)
	m.IncLiveFrameSent("legacy")
	m.IncLiveDroppedFrame("legacy")
	m.IncLiveOverflowClose("legacy")
	m.IncLiveTicketIssued()
	m.AddLiveEventsPublished("flow", 1)
	m.IncLiveSubscriptionError("ticket")
	m.ObserveHTTP("/", http.MethodGet, 200, time.Millisecond)
	m.IncHTTPAuthFailure("missing")
	m.ObserveASNLookup(time.Millisecond, "hit")
	m.SetASNCatalog(1, 1)
	m.IncASNCatalogRefresh("ok")
	m.SetASNCatalogLastSuccess(time.Now())
	m.SetNodeCounts(map[string]int{"online": 1})
	m.IncNodeMaintenanceError()
}

// familyLabels returns the label names shared by every metric in a family.
func familyLabels(family *dto.MetricFamily) []string {
	metrics := family.GetMetric()
	if len(metrics) == 0 {
		return nil
	}
	names := make([]string, 0, len(metrics[0].GetLabel()))
	for _, label := range metrics[0].GetLabel() {
		names = append(names, label.GetName())
	}
	return names
}

func counterValue(t *testing.T, counter interface{ Write(*dto.Metric) error }) float64 {
	t.Helper()
	var metric dto.Metric
	if err := counter.Write(&metric); err != nil {
		t.Fatalf("write metric: %v", err)
	}
	if metric.GetCounter() == nil {
		t.Fatalf("metric is not a counter: %s", strings.TrimSpace(metric.String()))
	}
	return metric.GetCounter().GetValue()
}

func gaugeValue(t *testing.T, family *dto.MetricFamily) float64 {
	t.Helper()
	if family == nil {
		t.Fatal("missing gauge family")
	}
	metrics := family.GetMetric()
	if len(metrics) != 1 {
		t.Fatalf("%s metrics = %d, want 1", family.GetName(), len(metrics))
	}
	gauge := metrics[0].GetGauge()
	if gauge == nil {
		t.Fatalf("%s is not a gauge", family.GetName())
	}
	return gauge.GetValue()
}
