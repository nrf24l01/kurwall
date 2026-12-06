# Coordinator Prometheus metrics

Goal: the coordinator exposes its own `/metrics`. Today `/metrics` on the public
HTTP server is swallowed by the SPA catch-all (`e.GET("/*", serveIndex)`) and
returns `index.html` with status 200, so any scrape silently yields no samples.

## Exposure

- New package `internal/coordinator/metrics`, mirroring `internal/agent/metrics`:
  custom `prometheus.Registry`, Go + process collectors, `Handler()`.
- Separate listener, not the SPA router: `server.metrics_addr` (default
  `":9100"`). Empty string disables metrics.
- Optional `server.metrics_token`; when set, `/metrics` requires
  `Authorization: Bearer <token>` and answers 401 otherwise. Default empty
  because the host port mapping is the exposure control.
- Compose maps it to loopback: `127.0.0.1:9100:9100`.
- Shut down with the other servers in `App.shutdown`.

## Cardinality rules

Labels are bounded enumerations only. Never label by node ID, event ID, batch
ID, IP, domain, user, trace ID, or raw URL path. HTTP `route` uses Echo's
`c.Path()` (`/api/v1/nodes/:id`), with `unmatched` for 404s.

## Catalog

### Build and runtime

| Metric | Type | Labels |
|---|---|---|
| `kurwall_coordinator_build_info` | gauge = 1 | `version`, `go_version` |
| Go and process collectors | — | `go_*`, `process_*` |

`process_start_time_seconds` supplies uptime; no duplicate gauge.

### Ingest pipeline (agent batches)

| Metric | Type | Labels |
|---|---|---|
| `kurwall_coordinator_ingest_batches_total` | counter | `result` = accepted, duplicate, in_flight, rejected |
| `kurwall_coordinator_ingest_events_total` | counter | `kind` = flow, dns, block, xray |
| `kurwall_coordinator_ingest_batch_size` | histogram | — |
| `kurwall_coordinator_ingest_duration_seconds` | histogram | `result` |
| `kurwall_coordinator_ingest_errors_total` | counter | `stage` = validation, state_store, event_store, commit |

### ClickHouse

| Metric | Type | Labels |
|---|---|---|
| `kurwall_coordinator_clickhouse_insert_duration_seconds` | histogram | — |
| `kurwall_coordinator_clickhouse_insert_errors_total` | counter | — |
| `kurwall_coordinator_clickhouse_rows_inserted_total` | counter | `kind` |
| `kurwall_coordinator_clickhouse_query_duration_seconds` | histogram | `operation` = flows, dns, blocks, traffic, stats |
| `kurwall_coordinator_clickhouse_query_errors_total` | counter | `operation` |
| `kurwall_coordinator_clickhouse_query_rows_total` | counter | `operation` |

### PostgreSQL

| Metric | Type | Labels |
|---|---|---|
| `kurwall_coordinator_postgres_up` | gauge | — |
| `kurwall_coordinator_postgres_pool_conns` | gauge | `state` = total, idle, acquired, max |
| `kurwall_coordinator_postgres_errors_total` | counter | `operation` = claim, commit, release |

### Agent sessions (gRPC)

| Metric | Type | Labels |
|---|---|---|
| `kurwall_coordinator_agents_connected` | gauge | — |
| `kurwall_coordinator_agent_sessions_total` | counter | `result` = new, replaced |
| `kurwall_coordinator_agent_disconnects_total` | counter | `reason` = stream_closed, write_error, error |
| `kurwall_coordinator_agent_session_overflow_total` | counter | — |
| `kurwall_coordinator_agent_heartbeats_total` | counter | — |
| `kurwall_coordinator_agent_policy_acks_total` | counter | `result` = applied, failed |
| `kurwall_coordinator_policy_push_duration_seconds` | histogram | `result` |
| `kurwall_coordinator_snapshot_build_duration_seconds` | histogram | `result` = ok, error |

### Dashboard streams (WebSocket)

| Metric | Type | Labels |
|---|---|---|
| `kurwall_coordinator_live_clients` | gauge | `kind` = legacy, filtered |
| `kurwall_coordinator_live_frames_sent_total` | counter | `kind` |
| `kurwall_coordinator_live_dropped_frames_total` | counter | `kind` |
| `kurwall_coordinator_live_overflow_closes_total` | counter | `kind` |
| `kurwall_coordinator_live_tickets_issued_total` | counter | — |
| `kurwall_coordinator_live_events_published_total` | counter | `kind` |
| `kurwall_coordinator_live_subscription_errors_total` | counter | `reason` = ticket, filter, origin |

### HTTP API

| Metric | Type | Labels |
|---|---|---|
| `kurwall_coordinator_http_requests_total` | counter | `route`, `method`, `status` |
| `kurwall_coordinator_http_request_duration_seconds` | histogram | `route`, `method` |
| `kurwall_coordinator_http_auth_failures_total` | counter | `reason` = missing, invalid, csrf, forbidden |

`status` is the numeric code; the route set is small and fixed, so the pair stays
bounded.

### ASN

| Metric | Type | Labels |
|---|---|---|
| `kurwall_coordinator_asn_lookup_total` | counter | `result` = hit, cached, error |
| `kurwall_coordinator_asn_lookup_duration_seconds` | histogram | — |
| `kurwall_coordinator_asn_catalog_prefixes` | gauge | — |
| `kurwall_coordinator_asn_catalog_asns` | gauge | — |
| `kurwall_coordinator_asn_catalog_refresh_total` | counter | `result` = ok, error |
| `kurwall_coordinator_asn_catalog_last_success_timestamp_seconds` | gauge | — |

### Nodes

| Metric | Type | Labels |
|---|---|---|
| `kurwall_coordinator_nodes` | gauge | `status` = online, offline, pending |
| `kurwall_coordinator_node_maintenance_errors_total` | counter | — |

Updated on register/disconnect and by the maintenance loop.

## Why these

- **Ingest** is the only write path from agents; latency and rejection reasons
  are what explain "agent is connected but events are missing".
- **ClickHouse and PostgreSQL** separate "coordinator is slow" from "database is
  slow", and query operations show which page degrades.
- **Agent sessions** expose the reconnect/overflow behaviour that used to fail
  silently.
- **Live streams** show whether dashboards are being served or dropped.
- **HTTP** gives latency per route without high-cardinality paths.
- **ASN** covers the enrichment that is best-effort and otherwise invisible.
- **Nodes** gives the online/offline split without querying Postgres.

## Testing

- Registry gathers and every family has the documented type/labels.
- Handler enforces the optional bearer token and returns 401 without it.
- Ingest records the right `result`/`kind` for accepted, duplicate, in-flight,
  validation failure, and store failure.
- ClickHouse wrapper records operation, errors and rows.
- Live hub updates client gauges on register/unregister and counts drops.
- HTTP middleware records route, method, status and auth failures.
- Cardinality guard: a test asserts no label named `node_id`, `event_id`,
  `batch_id`, `ip`, `domain` or `user` exists in the registry.
