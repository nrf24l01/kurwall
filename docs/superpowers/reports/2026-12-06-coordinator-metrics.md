# Coordinator Prometheus metrics

Status: implemented and verified.

## Exposure

- New package `internal/coordinator/metrics` with a custom
  `prometheus.Registry`, Go and process collectors, and a `/metrics` handler.
- Separate `http.Server` on `server.metrics_addr` (default `":9100"`). Whitespace
  or an explicit empty value disables the listener. The server is started and
  shut down alongside the HTTP and gRPC servers in `internal/coordinator/app`.
- `server.metrics_token` optionally requires `Authorization: Bearer <token>`.
  Missing or wrong credentials return `401`, with a constant-time comparison for
  equal-length tokens.
- The metrics listener never passes through the Echo SPA catch-all.
- Standalone Compose publishes the listener on `127.0.0.1:9100:9100`.

## Implemented metric catalog

### Build and runtime

- `kurwall_coordinator_build_info{version,go_version}` (gauge = 1)
- Go collector (`go_*`) and process collector (`process_*`)

### Ingest

- `kurwall_coordinator_ingest_batches_total{result}` — accepted, duplicate,
  in_flight, rejected
- `kurwall_coordinator_ingest_events_total{kind}` — flow, dns, block, xray
- `kurwall_coordinator_ingest_batch_size` (histogram)
- `kurwall_coordinator_ingest_duration_seconds{result}` (histogram)
- `kurwall_coordinator_ingest_errors_total{stage}` — validation, state_store,
  event_store, commit

### ClickHouse

- `kurwall_coordinator_clickhouse_up` (gauge) — scraped by pinging ClickHouse
  through `Store.Health` (3-second timeout)
- `kurwall_coordinator_clickhouse_insert_duration_seconds` (histogram)
- `kurwall_coordinator_clickhouse_insert_errors_total`
- `kurwall_coordinator_clickhouse_rows_inserted_total{kind}`
- `kurwall_coordinator_clickhouse_query_duration_seconds{operation}` (histogram)
  — flows, dns, blocks, traffic, stats
- `kurwall_coordinator_clickhouse_query_errors_total{operation}`
- `kurwall_coordinator_clickhouse_query_rows_total{operation}`

### PostgreSQL

- `kurwall_coordinator_postgres_up` (gauge) — scraped by pinging the pool with a
  2-second timeout
- `kurwall_coordinator_postgres_pool_conns{state}` — total, idle, acquired, max,
  read lazily through `pgxpool.Stat()` by a `GaugeFunc`
- `kurwall_coordinator_postgres_errors_total{operation}` — claim, commit, release

### Agent sessions

- `kurwall_coordinator_agents_connected` (gauge)
- `kurwall_coordinator_agent_sessions_total{result}` — new, replaced
- `kurwall_coordinator_agent_disconnects_total{reason}` — stream_closed,
  write_error, error
- `kurwall_coordinator_agent_session_overflow_total`
- `kurwall_coordinator_agent_heartbeats_total`
- `kurwall_coordinator_agent_policy_acks_total{result}` — applied, failed
- `kurwall_coordinator_policy_push_duration_seconds{result}` (histogram)
- `kurwall_coordinator_snapshot_build_duration_seconds{result}` (histogram) —
  ok, error

### Dashboard streams

- `kurwall_coordinator_live_clients{kind}`
- `kurwall_coordinator_live_frames_sent_total{kind}`
- `kurwall_coordinator_live_dropped_frames_total{kind}`
- `kurwall_coordinator_live_overflow_closes_total{kind}`
- `kurwall_coordinator_live_tickets_issued_total`
- `kurwall_coordinator_live_events_published_total{kind}`
- `kurwall_coordinator_live_subscription_errors_total{reason}` — ticket, filter,
  origin

### HTTP

- `kurwall_coordinator_http_requests_total{route,method,status}`
- `kurwall_coordinator_http_request_duration_seconds{route,method}` (histogram)
- `kurwall_coordinator_http_auth_failures_total{reason}` — missing, invalid,
  csrf, forbidden

Routes use Echo's matched `c.Path()`; unmatched requests and 404s aggregate under
`route="unmatched"`. Handler errors are mapped through `apperr`/`echo.HTTPError`
so failed requests keep their real status code.

### ASN

- `kurwall_coordinator_asn_lookup_total{result}` — hit, cached, error
- `kurwall_coordinator_asn_lookup_duration_seconds` (histogram)
- `kurwall_coordinator_asn_catalog_prefixes` (gauge)
- `kurwall_coordinator_asn_catalog_asns` (gauge)
- `kurwall_coordinator_asn_catalog_refresh_total{result}` — ok, error
- `kurwall_coordinator_asn_catalog_last_success_timestamp_seconds` (gauge)

### Nodes

- `kurwall_coordinator_nodes{status}` — online, offline, pending
- `kurwall_coordinator_node_maintenance_errors_total`

Node gauges are refreshed on startup, register, disconnect and every maintenance
tick.

## Wiring changes

- `internal/coordinator/config`: added `server.metrics_addr` (default `":9100"`,
  `KURWALL_METRICS_ADDR`, empty allowed) and `server.metrics_token`
  (`KURWALL_METRICS_TOKEN`). Empty `metrics_addr` is valid and disables metrics.
  A non-empty address must be a valid `host:port` with a port in 1–65535.
- `internal/coordinator/app`: builds the registry once, passes it to stores,
  services, hubs and the HTTP router, creates the separate metrics server, and
  shuts it down with the other servers.
- `internal/coordinator/store/postgres`: `SetMetrics` installs the scrape-time
  pool stat callback and the scrape-time `postgres_up` ping probe (2-second
  timeout); `Health` no longer writes the gauge. Batch claim/commit/release
  errors increment the operation counter.
- `internal/coordinator/store/clickhouse`: `SetMetrics` installs the
  scrape-time `clickhouse_up` probe through `Store.Health` (3-second timeout),
  plus named-return instrumentation for inserts and Flows/DNS/Blocks/Traffic/Stats
  queries.
- `internal/coordinator/service/events.go`: ingest result, batch size, duration,
  kind counters and stage errors. Persist-before-publish ordering is unchanged.
- `internal/coordinator/grpcapi`: session register/replace/remove, disconnect
  reasons, overflow, heartbeats, policy acks, push and snapshot durations.
- `internal/coordinator/live`: client gauge, ticket, frame/drop counters,
  published message counters and subscription errors.
- `internal/coordinator/httpapi`: request metrics middleware, auth failure
  counters, and router wiring.
- `internal/coordinator/service/asn.go`: lookup outcome/duration and catalog size
  /refresh/last-success gauges.
- `internal/coordinator/service/nodes.go`: node status gauges and maintenance
  error counter.
- `deploy/compose.standalone.yml`, `deploy/coordinator.yaml`,
  `docs/configuration.md`: listener, token and loopback mapping documented.

All metric methods are nil-receiver safe, so services constructed without
metrics in existing tests keep compiling and passing. Metrics calls do not affect
return values, ordering or error handling.

## Tests

Commands and results:

```text
$ go test ./...
# all packages: ok or [no test files]

$ go vet ./...
# no output

$ gofmt -l .
# no output

$ CGO_ENABLED=0 go build -o /tmp/coordinator-check ./cmd/coordinator
# exit 0
```

New tests:

- `internal/coordinator/metrics/metrics_test.go`
  - gathered registry contains every documented family, type and label set
  - Go and process collectors are present
  - cardinality guard rejects `node_id`, `event_id`, `batch_id`, `ip`, `domain`,
    `user`
  - 404/empty route maps to `unmatched`
  - postgres pool callback is lazy and runs once per state at scrape time
  - postgres and clickhouse health probes run once per scrape, follow the
    callback result, and default to 0 without a probe
  - bearer token accept/wrong/missing/wrong-scheme and open mode
  - nil metrics receiver safety
  - ClickHouse insert/query counters, errors and rows
- `internal/coordinator/config/metrics_test.go`
  - defaults, env overrides, explicit empty disable, address validation
- `internal/coordinator/service/events_metrics_test.go`
  - accepted, duplicate, in-flight, validation and store-failure results
- `internal/coordinator/httpapi/middleware/metrics_test.go`
  - matched route vs raw path, unmatched 404, missing/invalid auth, forbidden
- `internal/coordinator/live/hub_metrics_test.go`
  - client gauge on register/unregister, ticket counter
  - legacy slow-client broadcast drop increments
    `kurwall_coordinator_live_dropped_frames_total{kind="legacy"}`
- `internal/coordinator/grpcapi/hub_metrics_test.go`
  - `kurwall_coordinator_agents_connected` on register, remove and `Close`
  - `kurwall_coordinator_agent_session_overflow_total` through
    `session.enqueue` on a full send buffer

## Deviations from the design

1. **No filtered stream on this branch.** The live hub has only the legacy
   WebSocket client. Metrics emit `kind="legacy"`; the `filtered` series and
   `live_subscription_errors{reason="filter"}` exist and are initialized to zero
   but are never incremented. No filtered-stream behaviour was invented.
2. **`live_overflow_closes_total` has no production emit site.** The current
   live hub drops frames for slow clients instead of closing them. The counter is
   defined and initialized, but remains zero; changing drop-to-close would alter
   behaviour and was out of scope.
3. **`Metrics.Handler(token string)`** takes the token argument instead of a
   bare `Handler()` so it can own the optional bearer check. Behaviour otherwise
   mirrors `internal/agent/metrics`.
4. **ClickHouse wrapper test depth.** The ClickHouse store holds the upstream
   `driver.Conn` interface, and the repository has no injectable fake. Operation
   counters, errors and rows are covered at the metrics-recorder level; the
   wrapper call sites are covered by compilation, `go vet` and the existing
   query-builder tests. No fake ClickHouse driver was added.
5. **ASN lookup accounting** is attached to `ASN.Ensure` (cache hit / fresh cache
   / resolution error). Catalog metrics come from the service refresh loop,
   which is the component that knows the loaded range/ASN counts.

## Remaining concerns

- Node gauges run `ListNodes` on each register/disconnect and each 30-second
  maintenance tick. This is acceptable for expected deployments but adds one
  repository query per tick; a future change could update gauges incrementally.
- `subtle.ConstantTimeCompare` is constant-time only for equal-length inputs, so
  token length is observable through timing. This is normal for bearer-token
  comparison; hashing the presented and configured tokens before comparison
  would remove the residual signal if required.
- There is no application-level integration test that starts the separate
  metrics listener, because `app.New` requires live PostgreSQL and ClickHouse.
  The listener construction and shutdown paths are covered by review and build,
  and the handler/auth behaviour is unit-tested.
- `live_overflow_closes_total` and the `filtered` label need follow-up when the
  filtered dashboard stream and overflow-close behaviour land.

## Fix round 1

### `postgres_up` now probes at scrape time

`kurwall_coordinator_postgres_up` was previously set only inside
`postgres.Store.Health`, which runs on `GET /api/v1/health`. The Compose
healthcheck uses `/ping` and Prometheus scrapes `/metrics`, so the gauge stayed
at its initial value while PostgreSQL was healthy.

The gauge is now a `prometheus.GaugeFunc`: it calls a probe installed by
`Store.SetMetrics`, which pings the pool with a 2-second context timeout and
reports `1`/`0`. The probe runs once per scrape, is lazy before the first
scrape, has no polling goroutine, and is bounded by the timeout so a hung pool
cannot stall a scrape indefinitely. `Store.Health` no longer writes the gauge.
`SetPostgresUp` was removed because the probe is now the only source of truth;
no remaining call sites needed it.

### New `clickhouse_up` gauge

`kurwall_coordinator_clickhouse_up` was added as a scrape-time `GaugeFunc`.
`Store.SetMetrics` installs a probe that calls the existing
`clickhouse.Store.Health` (3-second timeout). It is registered in the catalog,
documented in `docs/configuration.md`, and appears in the ClickHouse section
above.

### Real-path counter confirmation

These are wired on the production paths, not just the metrics API:

- `IncLiveDroppedFrame("legacy")` runs in the `default` branch of
  `live.Hub.broadcast` when a slow dashboard client's send buffer is full.
  `TestSlowClientDropIncrementsDroppedFrames` drives `broadcast` with an
  unread client and asserts the counter becomes 1.
- `IncAgentSessionOverflow()` runs in `session.enqueue` when the non-blocking
  send hits the `default` branch. `TestSessionEnqueueOverflowIncrementsCounter`
  fills an unbuffered session, asserts `enqueue` returns false, the session is
  closed, and the counter becomes 1.
- `SetAgentsConnected` runs in `Hub.register`, `Hub.remove` and `Hub.Close`.
  `TestAgentsConnectedTracksRegisterRemoveAndClose` asserts the gauge follows
  1 → 2 → 1 → 0 through those methods.

### Verification

```text
$ go test ./...
# all packages: ok or [no test files]

$ go vet ./...
# no output

$ gofmt -l .
# no output

$ CGO_ENABLED=0 go build -o /tmp/coordinator-check ./cmd/coordinator
# exit 0
```

