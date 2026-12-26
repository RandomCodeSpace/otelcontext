# Changelog

All notable changes to **otelcontext** are documented in this file.

The format is based on [Keep a Changelog 1.1.0](https://keepachangelog.com/en/1.1.0/),
and this project follows [Semantic Versioning 2.0.0](https://semver.org/spec/v2.0.0.html).
While otelcontext remains pre-1.0, every commit on `main` is the canonical
version identifier (`git rev-parse HEAD`). Per-tag release notes are published on
[GitHub Releases](https://github.com/RandomCodeSpace/otelcontext/releases).
This file's `Unreleased` section tracks what has landed on `main` since the
most recently published tag.

## [Unreleased]

## [0.6.9] - 2026-12-27

Includes every v0.6.8 change; v0.6.8 was tagged but never published. No schema change. Upgrade from v0.6.7 by replacing the binary; from older releases follow the v0.6.7 notes. Read the **Changed** items below first: they can affect purge scripts and dashboards.

### Security

- Build with Go 1.26.12 (`go.mod`, both Containerfile builders, and the bundled Prometheus image tag `3.15.0-go1.26.12-xnet0.64.0`). It fixes [GO-2026-6859](https://pkg.go.dev/vuln/GO-2026-6859), [GO-2026-7037](https://pkg.go.dev/vuln/GO-2026-7037), [GO-2026-7039](https://pkg.go.dev/vuln/GO-2026-7039), [GO-2026-7049](https://pkg.go.dev/vuln/GO-2026-7049), [GO-2026-7051](https://pkg.go.dev/vuln/GO-2026-7051) and [GO-2026-7052](https://pkg.go.dev/vuln/GO-2026-7052) in the standard library.
- Update `klauspost/compress` to 1.20.3 ([GO-2026-6865](https://pkg.go.dev/vuln/GO-2026-6865)), OpenTelemetry Go to 1.48.0 ([GO-2026-6974](https://pkg.go.dev/vuln/GO-2026-6974), [GO-2026-6975](https://pkg.go.dev/vuln/GO-2026-6975)), gRPC to 1.85.0 and `golang.org/x/net` to 0.64.0. The bundled Prometheus image gets the same `compress` and `x/net` versions.

### Changed

- **`/api/admin/purge` deletes only the data of the request tenant.** Before, it deleted the old data of all tenants. To purge several tenants, call it once for each tenant. It now deletes in small batches, so ingestion can continue between them. Scheduled retention still covers all tenants.
- **The `path` label of the HTTP metrics now has route patterns** instead of raw request paths, and unusual methods share one `method` value. Update dashboards and alerts that filter on raw paths.
- HTTP request headers are limited to 64 KiB. The Go default before was 1 MiB.
- The service map can be empty for a short time after a start, until GraphRAG or the database has data for the tenant.

### Fixed

- The WebSocket log hub and the WebSocket event hub no longer panic when a client disconnects, or the server stops, while a message is sent to that client (#327, #329).
- OTLP traces, logs and metrics without a `resource` no longer stop the process. A panic in an export worker is now returned as an error and counted, and its exemplar bytes are released (#328).
- A client can no longer create unlimited metric series with random HTTP paths, HTTP methods or MCP tool names (#330).
- The admin purge no longer deletes data of other tenants or holds one long transaction, and it reports a database timeout as an error (#331).
- The service map of a tenant without data no longer shows services of other tenants (#332).
- Extreme histogram bucket indexes no longer overflow in aggregate mode. An exponential histogram point with observations in buckets outside the possible range is refused and counted in `partial_success`. Sketch sums and percentiles stay finite, and startup recovery can read a stored sketch that has an infinite sum (#333).
- In aggregate mode, the live service map no longer shows counts that are too high when several requests in one commit update the same series. The stored totals were always correct (#334).

## [0.6.8] - 2026-10-21

No schema change. Upgrade from v0.6.7 by replacing the binary; from older releases follow the v0.6.7 notes.

### Fixed

- The instance call graph no longer freezes once it holds 20,000 entities (instances plus directed instance pairs). Before, entities stayed in memory for the whole `HOT_RETENTION_DAYS`, so with a few hundred instances and normal pod churn the bound filled and every new instance and call edge was refused until restart. At the bound, flushed entities idle for at least 15 minutes are now forgotten from memory, least recently seen first; their rows and buckets stay in the database. A live set that genuinely exceeds the bound is still refused and counted. Startup reloads the most recently seen 20,000 rows instead of refusing to start when more are retained.
- "Limited coverage" on the service map now means observed data is missing from the answer: a loss inside the requested range, a failed flush, or the 50,000-row read bound. The display limits (100 nodes, 200 edges) still set `truncated` and show "result truncated", but no longer mark coverage limited, so a map with more than 100 services is no longer always "limited". Lifetime loss counters no longer mark every later answer limited.

### Added

- `/api/topology/graph` metadata breaks losses down by reason: `process_drop_reasons` (`invalid_identity`, `out_of_window`, `unknown_entity`, `invalid_span`, `entity_cap`, `children_cap`, `pending_cap`), `process_unmatched_reasons` (`expired`: the parent span did not arrive within five minutes; `evicted`: the 100,000-span join buffer was full; `unknown_endpoint`), and `last_loss`. The service-map coverage tooltip lists them.
- `otelcontext_instance_graph_lost_total{kind="dropped"|"unmatched",reason}` and `otelcontext_instance_graph_size{kind="spans"|"waiting"|"entities"|"pending"}`, sampled on each five-second flush, so the join buffer and entity bound can be watched before they fill.

## [0.6.7] - 2026-10-21

Includes every v0.6.6 change; v0.6.6 was tagged but never published. Upgrading from v0.6.4 or v0.6.5 advances the main schema from 6 to **7** (older releases migrate through every intermediate version): follow the [v0.6.6 release notes](docs/release-notes/v0.6.6-ui-redesign-ingest-hardening.md) and run `otelcontext migrate up` before starting the new binary.

### Security

- Build with Go 1.26.10 (`go.mod`, both Containerfile builders, and the bundled Prometheus image tag `3.15.0-go1.26.10-xnet0.60.0`). It fixes [GO-2026-6809](https://pkg.go.dev/vuln/GO-2026-6809) (CVE-2026-111943): `crypto/x509` `Certificate.Verify` now distrusts known-compromised intermediate certificates, which affects outbound TLS verification such as PostgreSQL `verify-full` and Azure Entra. v0.6.6 was tagged before the advisory was published and is not published.

## [0.6.6] - 2026-10-21

Main schema advances from 6 to **7**: run `otelcontext migrate up` before starting the new binary. See the [v0.6.6 release notes](docs/release-notes/v0.6.6-ui-redesign-ingest-hardening.md) for upgrade, rollback and client-visible changes.

### Changed

- **Main schema 7** adds `idx_spans_tenant_start` on `spans (tenant_id, start_time)`, so tenant-scoped span windows seek one tenant's rows instead of every tenant's rows in the window. Existing SQLite and PostgreSQL databases require `otelcontext migrate up` with writers stopped; a schema-6 binary refuses the upgraded ledger. See `docs/OPERATIONS.md`.
- OTLP spans and log records with malformed IDs are refused instead of stored. A span needs a 16-byte trace ID and an 8-byte span ID, neither all zero, and an empty or valid parent span ID. A log record's IDs may be empty, but present ones must be valid. A span link with a malformed ID is dropped and its span kept. Refused records reach nothing downstream, are counted exactly in `partial_success` (`rejected_spans`, `rejected_log_records`) with a reason, and on `otelcontext_ingest_rejected_total{signal,reason="invalid_id"}`. The rest of the batch is accepted and clients must not retry it.
- Redesigned the web UI as three full-viewport pages that share one design system: Carbon palette, self-hosted Geist fonts, Lucide icons.
  - **Overview** (`/`) is the new landing page. It shows a plain-language health summary, KPIs, the services that need attention, a domain map, services by health with per-instance pips, and storage and ingestion figures.
  - **Service map** (`/service-map`) is a layered view with services, instances and hosts. Focusing a service shows its instances with instance-to-instance call edges and "runs on" links to their hosts.
  - **Explorer**: the existing GraphRAG application map moved from `/` to `/explorer` and was restyled to match. Its deep links (`?service=`, `?tab=`, `?group=host`) are unchanged apart from the path.
- The README hero image is now a screenshot of the Overview page.

### Fixed

- Reject incoming NaN and infinite gauge/sum samples before aggregate reduction, so they cannot poison a shared SQLite commit. Report exact OTLP partial-success counts, or a projection warning when a PromQL backend already accepted the samples. Honor `NO_RECORDED_VALUE` gap markers. Overflow caused by extreme finite values during aggregate merging remains outside this fix.
- OTLP/HTTP JSON requests now read `traceId`, `spanId` and `parentSpanId` as hex, as the OTLP specification requires. Before, they were read as base64, so spec-compliant JSON exporters lost every span from the instance map. Clients that sent base64 IDs are still accepted. Unknown JSON fields are now ignored, as the specification requires, instead of failing the request with 400. Protobuf requests were never affected.
- On SQLite, the in-memory graph rebuild, its tenant discovery and the `/api/system/graph` service-map query no longer scan every span a tenant has retained (about 5 s at 1.4M spans) while holding the only database connection: the rebuild every 60 s, and the service-map query on the first request after startup. Topology reads stalled for up to 5 s and returned 504. Tenant-scoped reads use the schema-7 index above; tenant discovery uses the `start_time` index.
- The Explorer's minimap, legend and zoom controls moved into a footer below the map, so they no longer cover service cards. Edge labels sit on their own edge on an opaque plate, clear of other edges, cards and labels; a label with no clear spot falls back to its call count or is left off, and the edge's tooltip keeps the full text. The minimap follows the graph's shape, so host layouts stay readable, and its viewport box is always fully drawn.
- Services seen only by the pre-sample topology observer no longer report `critical` right after startup. They now report the health of a service with no failures until real measurements arrive.

## [v0.6.5] - 2026-10-20

### Fixed

- Log the original storage error at ERROR level when an aggregate-mode ingest
  commit fails unexpectedly. OTLP clients still receive the generic retryable
  error without database details. This makes commit failures diagnosable at the
  default log level; it does not fix the underlying storage failure or change
  persistence, retry, or schema behavior.

## [v0.6.4] - 2026-10-20

### Added

- Opt-in local PromQL using the upstream Go engine and original OTLP samples in
  OtelContext's SQLite or PostgreSQL database. HTTP and MCP queries need no
  separate Prometheus server. The existing external backend remains available.
- A service and instance map at `/service-map`, with environment separation,
  directed calls, host placement, bounded neighborhoods, and identity and
  coverage details. The existing explorer remains available.
- Storage and ingestion statistics showing main and aggregate database files,
  WAL/SHM sidecars, available disk, Go heap, export counts, and server ACK p99.

### Changed

- Additive main-database migrations 5 and 6 create original metric-sample and
  instance-topology tables. Run `migrate up` before production startup.
- Local PromQL retains samples from activation onward, follows
  `HOT_RETENTION_DAYS`, and requires cumulative counters and histograms.
  Existing summarized metric history is not reconstructed.
- Read the [upgrade steps and feature limits](docs/release-notes/v0.6.4-local-promql-instance-map.md)
  before upgrading. The new storage and topology paths have focused correctness
  checks; the earlier production load results do not measure their capacity.

## [v0.6.3] - 2026-10-20

### Fixed

- Retained dashboard, traffic and service-map reads use hourly rollups and
  service summaries while preserving exact totals, snapshot consistency,
  latency provenance and authoritative five-minute fallback. Dictionary value
  lookup and retention cleanup avoid unnecessary retained-history scans.
- MCP trace and investigation tools read persisted evidence after restart,
  disclose partial history and identity loss, and bound trace/log reads before
  materialization. Time-relative and PromQL results avoid stale cache reuse.
- SQLite `migrate up` provisions and backfills configured log FTS even when
  schema 4 is already exact. Production startup validates the configured index
  without silently repairing it.
- Ingestion admission accounts for queued bytes and bounded commit waiters.
  Readiness uses an independent SQLite probe; disk pressure includes database
  sidecars and external configured stores. Host-only telemetry retains host IDs,
  and rate limits use the socket peer unless trusted proxies are configured.

### Changed

- Add singleton Kubernetes/Istio deployment manifests with a configured
  4 CPU/8 GiB stack split: app 3 CPU/6 GiB, Prometheus 1 CPU/2 GiB. OS and
  infrastructure overhead are additional. Go parallelism, heap and disk budgets
  remain unchanged by this partition.
- Set the bounded production-200 sustained all-signal ACK p99 target to an
  inclusive 600 ms over 360 seconds. Burst remains an inclusive 1,000 ms over
  the full 60 seconds; HTTP/MCP limits remain 15/5 seconds. Existing r4
  measurements meet the revised local targets without a rerun; the historical
  500 ms FAIL remains unchanged.
- Read the [upgrade steps and readiness qualifications](docs/release-notes/v0.6.3-readiness.md)
  before upgrading. Aged history and separate capacity fixtures do not establish
  fresh dense combined history, a real seven-day soak, or deployment acceptance.

## [v0.6.2] - 2026-10-19

### Added

- Optional tenant-bound Prometheus backend for ingested metrics, with native
  OTLP forwarding before local projection and a cumulative `NoTranslation`
  contract. Leaving `PROMETHEUS_URL` unset preserves local ingestion and reads.
- HTTP instant and range PromQL queries, retained metric-name discovery, and
  MCP `promql_query` and `promql_query_range` tools. Backend envelopes retain
  labels, timestamps, warnings, and errors; PromQL results are not cached.
- Separate bounded query and ingest admission, request/response byte limits,
  and optional required-backend readiness and metric acknowledgments.
- Readable MCP system-graph resource using the tool execution bounds.

### Changed

- Release preflight requires the exact Go version in `go.mod`.
- Storage schema 4 adds the span timestamp index used by retention cleanup.
  Follow the [upgrade and rollback instructions](docs/release-notes/v0.6.2-retention.md)
  before starting this version on an existing database.
- This release adds an optional metrics backend. It does not grant 200-service
  production approval or certify aggregate capacity.

### Fixed

- SQLite retention deletes use timestamp indexes and tenant-correlated orphan
  checks, avoiding full retained-table scans when no records have expired.
- Cancelled exemplar cleanup no longer starts the aggregate retention callback.
- Preserve the release tag supplied by `-X main.Version` so `--version`
  reports the signed artifact version; unstamped builds retain their fallback.

### Security

- Carry the verified Go 1.26.9 and `golang.org/x/net` v0.60.0 security pins,
  with compatible `x/crypto`, `x/sync`, `x/sys`, and `x/text` versions.

## [v0.6.1] - 2026-09-21

### Changed

- Replaced the radial service map with a directed flow workspace, a left
  neighborhood index, and a complete system overview. Navigation groups contain
  at most eight services and do not imply application or team ownership.
- Added exact cross-neighborhood dependency evidence and Back navigation that
  restores the previous scope, selection, and viewport.
- Service cards retain readable labels when using Fit. Smooth flow edges retain
  direction arrows, error colors, keyboard selection, and generous click targets.
- Services without observed dependencies have a searchable inventory. Existing
  service and host inspectors, MCP investigation, themes, and mobile paths remain.

### Added

- Real-OTLP 150-service fixtures and browser checks for connected, disconnected,
  mixed, and single-component systems, including overview coverage, readable
  geometry, stable refresh, and boundary navigation.
- Pinned, locally embedded Dagre layout assets with MIT notices and provenance.
  Builds and runtime operation require no Node.js, frontend build, or CDN.

### Fixed

- Release browser checks now use native Enter events across inspector focus changes,
  preventing the test driver from opening and immediately closing the inspector.
- Scanner installation accepts binary packages only. The manual gate restricts HTTP
  destinations to loopback. Go workflows disable automatic toolchain upgrades, and
  the release script enforces the Go 1.26.5 maximum while retaining Go 1.25.13 builds.

## [v0.5.0] - 2026-09-05

### Added — aggregate metrics engine (production-readiness epic #194)

- **Aggregate engine** (`internal/aggregate/`, opt-in via
  `AGGREGATE_MODE=legacy|aggregate-shadow|aggregate`, default `legacy`):
  five-minute tumbling windows reduce spans, logs, and metrics into
  per-series deltas — SeriesKey identity through a durable dictionary,
  scale-4 exponential latency sketch for percentiles (p99 with a reported
  accuracy bound), OTLP histogram completeness rules (negative-bucket
  distributions never publish a fabricated whole-distribution percentile),
  route normalization, `AGGREGATE_METRIC_DIMS` attribute allowlist, and
  cardinality caps with `__other__` rerouting.
- **Durable aggregate store** (SQLite): per-series/window delta log with
  group commit; the durable aggregate commit IS the OTLP Export ACK; crash
  recovery replays mutable windows; fail-closed schema
  (`AGGREGATE_ALLOW_REBUILD=true` to destroy and recreate on mismatch);
  dictionary GC with persisted high watermarks so IDs are never reused.
- **Read contract**: scalar totals via SQL SUM (structurally untruncatable),
  percentiles via sketch merge, generic rows capped with an honest
  `truncated` flag; responses carry coverage (`OtelContext-Data-Coverage`)
  and request-basis counts named as such.
- **Engine-sourced topology**: service-map nodes AND edges from one
  tenant/range query under one ownership snapshot; bounded finalized-horizon
  restore at startup; the GraphRAG edge side-channel is gone from aggregate
  responses.
- **Aggregate runtime readiness probes** on `/ready`: store reachability,
  commit-failure streak, admission saturation, finalizer progress, delta-log
  age, and disk watermark — `/live` stays process-only.
- **Per-tenant bearer identity** (`API_TENANT_KEYS_FILE`): tenant-bound keys
  for HTTP, WebSocket (auth subprotocol), and gRPC; only digests are held in
  memory.
- **Bounded exemplar retention** replacing the sampler in aggregate mode,
  with explicit disk-budget arithmetic inside the 8 GiB envelope.
- **Seven-day durability gate** (`test/gate/`): full-density prefill, 3 h
  sustained 10k pts/s plus burst and kill -9 under a 2-vCPU/4G cgroup;
  passing report committed under `docs/gates/`.

### Changed

- SQLite log search now enables FTS5 by default. It uses stemmed token-prefix
  matching with BM25 ranking, while `trace_id` remains an exact filter. Set
  `LOG_FTS_ENABLED=false` to keep the LIKE path. FTS tables are installed only
  when `DB_AUTOMIGRATE=true`; an existing database without the index continues
  to use LIKE until an operator provisions it. The index adds
  workload-dependent disk and write overhead.
- SQLite applies its managed PRAGMAs to every physical connection in the pool.
  The default idle pool now matches the runtime default: 25 connections for
  non-SQLite databases and one for SQLite.
- Production mode accepts SQLite without a waiver and treats API
  authentication and TLS as independent opt-ins. The former
  `OTELCONTEXT_ALLOW_SQLITE_PROD` and
  `OTELCONTEXT_ALLOW_INSECURE_GRPC` flags remain accepted as deprecated no-ops.
  Configured authentication and TLS still take effect.
- API render caches are capped at 256 entries and 16 MiB each. Cache keys use
  canonical request parameters and preserve ETag behavior.
- The unused legacy in-memory metric ring is no longer allocated. Metric
  queries still use their existing storage paths, and the compatibility ring
  gauges remain exported at zero.
- Host-only telemetry has a home (#280, #287): a resource carrying `host.name`
  or `host.id` and no `service.name` is identified as `host/<host.name>`
  (`host/<host.id>` without a name) in legacy and aggregate modes, so
  hostmetrics no longer collapse across hosts under `unknown-service`. A
  resource with neither attribute keeps `unknown-service`. The `host/` prefix
  is reserved: a client-declared `service.name` inside it is accepted as sent
  and counted on `otelcontext_ingest_reserved_service_prefix_total{signal}`.
- `AGGREGATE_METRIC_DIMS` keys fall back to the resource attribute when the
  point lacks them (#279), so `system.cpu.utilization:host.name` splits per
  host. A key missing from both point and resource still yields `DimsID=0`;
  the dim caps and `otelcontext_ingest_metrics_dims_rejected_total` are
  unchanged.
- Dashboard, traffic, service-map, and WebSocket reads come from the
  aggregate engine in aggregate mode; the UI shows coverage badges,
  accuracy labels, and epoch-aware WebSocket state.
- Legacy TSDB and ring buffer are not started in aggregate mode; GraphRAG
  consumes aggregates instead of rebuilding from raw spans.
- TypeScript pinned to 6.0.3 (inside typescript-eslint's peer range) and a
  new `ui-build` CI job typechecks, builds, and tests the frontend on every
  PR — frontend breakage is no longer invisible until tag time.
- `scripts/release.sh --release` marks the GitHub release as a pre-release
  only when the tag carries a pre-release identifier, matching GoReleaser's
  `prerelease: auto`.
- Draft-first releases (#253): `scripts/release.sh` tags only when every
  required status check on protected `main` is `success` for HEAD, gains
  `--dry-run`, and `--release` now opens a draft; `.goreleaser.yaml` sets
  `release.draft: true` and `use_existing_draft: true` so signed assets land
  on that draft, and `release.yml` publishes it only after the
  release-candidate proofs approve limited production.
- Dependency refresh across 15 update PRs: OTel collector/SDK group, gRPC +
  protobuf, GORM group, React group, vite group, lucide-react 1.x,
  Radix tabs, azure azcore, klauspost/compress, glebarez/go-sqlite,
  prometheus client_golang, x/sync, testcontainers, pinned GitHub Actions.

### Fixed

- Aggregate HTTP, MCP, and realtime reads now propagate request cancellation
  through their query fan-out.
- The DLQ refuses a single envelope that exceeds its disk budget before it
  evicts recoverable entries, and aborts an enqueue when an old entry cannot be
  removed.
- FTS log searches with a service filter now qualify `logs.service_name`,
  avoiding the ambiguous-column error that forced an unnecessary LIKE
  fallback.
- **realtime**: WebSocket hub shutdown deadlock and WaitGroup misuse —
  graceful shutdown could hang forever against connection churn.
- **api**: aggregate reads whose range exceeds the read-range cap are
  clamped and declared via `OtelContext-Requested-Start` /
  `OtelContext-Effective-Start` headers instead of failing with 500; selector
  errors now map to 400 (#217).
- **aggregate**: the dashboard percentile path streams sketch rows in one
  unordered pass instead of a sorted, keyset-paged drain — wide-range
  dashboard queries no longer take minutes (#219).
- **ingest**: `Processed` counts completed batches, not picked-up ones;
  DLQ capture on pipeline DB failure; per-tenant admission; exemplar
  saturation never fails an acked Export.
- **aggregate**: request-basis counting and complete reads; commit-failure
  semantics (staged baselines, admission backoff); delta log pre-merged per
  series+window with bounded finalize.
- **storage**: legacy graph error-status matching and tenant-safe trace
  reads.
- **ci**: scanner versions pinned (pip, semgrep, jscpd) and dependency
  lifecycle scripts disabled (`npm ci --ignore-scripts`) in security and
  release workflows.

## [v0.4.0-beta.1] — 2026-06-19

### Changed

- **Topology scaled to 100–200 services** across GraphRAG, MCP, storage, and
  the UI, with labelled cardinality overflow.

### Fixed

- **release**: install syft in `release.yml` (GoReleaser SBOM step) and add
  `workflow_dispatch` recovery so a failed tag-push run can be re-built and
  signed against the existing immutable tag.

## [v0.3.1] — 2026-06-18

### Changed

- `STORE_MIN_SEVERITY` defaults to `WARN` for **all** database drivers (was
  SQLite-only): INFO/DEBUG logs still feed in-memory GraphRAG/Drain but are
  not persisted unless explicitly configured.
- Dependency refresh (azure group, x/sync, grpc, pgx, websocket, mssqldb,
  compress, vitest/typescript/eslint groups, pinned actions).

### Added

- goreleaser release + cosign keyless signing workflow (#116): tagged
  releases ship signed checksums and SPDX/CycloneDX SBOMs.
- Drain miner fuzz target for Scorecard's Fuzzing check.

### Fixed

- **graphrag**: `SignalStore.LogClusters` bounded (TTL + per-tenant cap).
- **ui/graphrag**: sunflower service map at scale — flow direction,
  blast-radius rendering.

## [v0.3.1-beta.1] — 2026-06-18

### Changed

- Service map moved to a dagre layered layout on React Flow: routed edges,
  level-of-detail, draggable nodes; orphaned hand-rolled map helpers pruned.

## [v0.3.0] — 2026-06-17

### Changed — map-centric "Service Map" UI redesign

- The home is now a single live **Service Map**: a sunflower/phyllotaxis radial
  layout (most-critical at center) that scales 7→120+ services, with system
  vitals in the header, a recent-anomaly strip (15m/30m/1h counts + service
  chips), and the Inspector docked on selection.
- Logs and Traces are no longer human screens — they are served by the MCP
  `search_logs`/`trace_graph` tools; the nav collapses to Service Map + ⌘K.

## [v0.3.0-beta.1] — 2026-06-12
### Fixed — production OOM restarts (memory-survival series)

- **AnomalyStore memory blowup** (merged from `fix/sqlite-survival-hardening`): stable
  per-(service,type) anomaly IDs replace one-node-per-10s-tick; the O(N²)
  PRECEDED_BY edge mesh that heap profiling attributed 84% of live heap to is
  gone (AnomalyStore 272 MB → 2.6 MB in soak).
- **GOMEMLIMIT safety net**: startup sets a soft limit (env honored, else 75%
  of the cgroup/host budget via new `internal/membudget`).
- **Byte-bounded ingest queue**: `INGEST_PIPELINE_MAX_BYTES` (512 MB; 128 MB on
  SQLite) — the item-count queue could hold GBs; at the cap even error/slow
  batches get 429/`RESOURCE_EXHAUSTED` (reason `bytes_full`).
- **GraphRAG bounds**: per-tenant span cap (`GRAPHRAG_MAX_SPANS_PER_TENANT`,
  500k), SQLite trace TTL 1h→30m (`GRAPHRAG_TRACE_TTL`), idle-tenant store
  eviction (`GRAPHRAG_TENANT_IDLE_TTL`, 24h; default tenant immune),
  SignalStore metric nodes bounded (2000/tenant + 24h TTL), anomaly
  correlation walk capped at 1000.
- **TSDB ring buffers**: keys are now tenant-scoped (`tenant|service|metric`
  — fixes a cross-tenant data-isolation breach) and ring creation is capped at
  `METRIC_MAX_CARDINALITY` (previously bypassed the cardinality check).
- **SQLite maintenance**: the automatic daily full `VACUUM` (10–60 min
  exclusive lock → 429 storm → queue/RAM spiral) is replaced by
  `PRAGMA optimize` + `incremental_vacuum(10000)`; restore via
  `RETENTION_FULL_VACUUM=true` or `POST /api/admin/vacuum`. New DB files are
  created `auto_vacuum=INCREMENTAL`.
- **Budget-scaled SQLite PRAGMAs**: page cache = budget/32 ∈ [64 MB, 256 MB],
  mmap = budget/8 ∈ [256 MB, 1 GB] (4 GB host → 128 MB + 512 MB); overrides
  `SQLITE_CACHE_SIZE_KB` / `SQLITE_MMAP_SIZE_BYTES`; fail-closed stanza kept.
- Cherry-picked security/correctness quick-wins: cross-tenant read escape via
  `X-Tenant-ID` closed, token-bucket sampler math fixed (rate < 1.0 dropped
  ~100% of healthy spans — SQLite's 0.05 default persisted almost nothing),
  negative limit/offset clamps on `/api/logs` + `/api/traces`, MCP error
  results no longer cached and `trace_graph` response capped.

### Added — observability

- `PPROF_ADDR` (default `127.0.0.1:6060`): `net/http/pprof` on a dedicated
  loopback listener.
- Store census gauges: `otelcontext_graphrag_store_entities{entity}`,
  `otelcontext_graphrag_store_edges{store}`, `otelcontext_tsdb_ring_series_active`,
  `otelcontext_drain_templates_active`, `otelcontext_ingest_pipeline_queue_bytes`,
  `otelcontext_graphrag_tenants_evicted_total`, `otelcontext_tsdb_ring_series_rejected_total`.

### Changed — performance

- `GetServiceMapMetrics`: node stats aggregate in SQL and the edge pass scans
  a narrow projection — the per-row zstd decompression of span attributes is
  gone (benchmark: 22 ms/5 MB vs 37 ms/15 MB on 5k spans; scales with row
  count). Also fixes node `error_count` being permanently 0. The
  `/api/metrics/service-map` response is cached 30s per tenant+window.
- GraphRAG DB rebuild is incremental via per-tenant high-water-mark (was a
  full 1h-window re-read every 60s); the 10s anomaly scan skips tenants with
  no new ingest events.
- HTTP serving: UI assets ship brotli/gzip precompressed with
  `Cache-Control: immutable` + content hashing; `index.html` gets `no-cache`
  + ETag; SPA fallback for client-side routes; GET `/api/*` responses are
  gzipped; `/api/system/graph`, `/api/metrics/dashboard`, `/api/stats` honor
  `If-None-Match` → 304 with a shared 10s render cache.

### Changed — frontend rewrite complete (phases C3–C7)

- New Triage home at `/`: anomaly strip (MCP `get_anomaly_timeline`) + ranked
  worst-first service feed. The cytoscape physics graph is replaced by a
  deterministic layered SVG flow map (own ~300-line layout; −500 KB raw of
  graph-lib payload; map route now ~5 KB gz), keyboard-walkable, with a
  blast-radius overlay (`/map?impact=svc`).
- Service Inspector (docked panel / bottom sheet) with Overview, Dependencies,
  **Why** (`root_cause_analysis`) and **Impact** (`impact_analysis`) tabs —
  the MCP triage verbs as human-clickable actions. Investigation Trail:
  URL-encoded drill-down breadcrumbs (`?trail=`), shareable and reload-safe.
- `/traces` (virtualized table + real time-positioned SVG waterfall) and
  `/logs` (live tail over the bounded WS ring buffer, virtualized,
  severity pills, context/trace cross-links).
- ⌘K command palette (navigate / services / triage actions / utilities),
  `g m/t/l/h` chords, `?` shortcut sheet.
- `@ossrandom/design-system`, the legacy Dashboard and the MCP Console are
  removed (uplot/clsx/fontsource deps too); nav is exactly
  Triage / Flow Map / Traces / Logs. Bundle budgets tightened to actuals+10%:
  initial JS ≤118 KB gz, initial CSS ≤6 KB gz, every lazy chunk ≤10 KB gz.

### Changed — frontend foundation (rewrite phases C1–C2)

- New data layer: TanStack Query (visibility-aware polling — hidden tabs stop
  hitting SQLite), single WebSocket manager with jittered backoff and a
  bounded 5k log ring buffer, `apiFetch` with AbortSignal, percent-formatting
  bugs fixed centrally.
- New responsive shell: System Pulse bar (health/err/p99/DB size, 3-state
  live indicator), bottom tab bar (<768px) / icon rail / labeled rail
  (≥1440px), Connect popover, token CSS (`tokens.css`) with dark/light themes,
  reduced-motion + contrast support. Routing via wouter; deep links served by
  the SPA fallback. CI-able bundle budget gate (`npm run check-budgets`).

## [v0.2.0-beta.6] — 2026-06-05

This is the first release cut with the **source-only + build-on-tag** flow: the
built UI is embedded into the tagged commit (not committed to `main`), so
`go install github.com/RandomCodeSpace/otelcontext@v0.2.0-beta.6` yields a
UI-complete binary. (Supersedes the premature `v0.2.0-beta.5` tag, which had
committed the built UI to `main`.)

### Added

- **Frontend rebuild** ([#98]) — a new default **Dashboard** (system-health
  gauge, traffic/errors, top failing services, recent anomalies, platform
  health); a **scalable service map** (cytoscape / cose-bilkent) that keeps
  every node on screen from 1→200 services, sizes nodes by edge degree, and
  reveals a node's edges + stats on hover/click; and an **MCP Trial console**
  (list-detail over the 7-tool surface with dynamic tool forms, result views,
  history, and a live `/mcp` SSE stream).
- **Source-only `main` + build-on-tag release flow** ([#99]) —
  `scripts/release.sh` / `make release VERSION=…` build the UI and embed it
  into a detached release commit that the tag points to, so
  `go install …@<tag>` is UI-complete while `main` carries no build artifacts
  (`internal/ui/dist` is gitignored except `.gitkeep`; `//go:embed all:dist`).
- **SQLite survival tuning for 120-service production load** ([#91]):
  - Fail-closed PRAGMA stanza in `internal/storage/factory.go` —
    `journal_mode=WAL`, `synchronous=NORMAL`, 256 MB page cache, 1 GB
    mmap, 64 MB WAL cap, `busy_timeout=5000`.
  - Per-driver config defaults — `config.applyDriverDefaults` overrides
    9 tunables (conn pool, ingest workers/queue, metric cardinality,
    store-min-severity, sampling rate, gRPC stream cap, `LOG_FTS_ENABLED`)
    when `DB_DRIVER=sqlite` and the operator did not set the env var
    explicitly. See [`CLAUDE.md`](CLAUDE.md) "SQLite per-driver defaults"
    for the full table.
- **Multi-tenancy across the stack** — tenant context plumbed end-to-end:
  - GraphRAG: in-memory stores partitioned per tenant + query context
    propagation. ([#27], RAN-37)
  - GraphRAG: `tenant_id` column on persisted entities/relationships,
    scoped reads, online backfill of legacy rows. ([#30], RAN-38)
  - Storage: tenant-scoped uniqueness constraint on `trace_id` so two
    tenants can ingest the same trace id without collisions. ([#29], RAN-21)
  - MCP + vector DB: tenant context on every MCP tool call, vector index
    isolation per tenant. ([#31], RAN-39, RAN-20)
- **Entra ID authentication, retention, and pre-UI hardening** —
  multi-tenant Entra integration, configurable per-tenant retention, plus
  the pre-UI request/response hardening pass. (`65bc069`)
- **Backend robustness for 100–200 services** — capacity, batching, and
  back-pressure work to support medium-sized OTLP fan-in without head-of-
  line blocking. ([#24])
- **OpenSSF Best Practices + Scorecard scaffolding** ([#34], RAN-53)
  - `.github/workflows/scorecard.yml` — supply-chain analysis on push to
    `main` + weekly cron + workflow_dispatch, SARIF → Security tab, all
    actions SHA-pinned per Scorecard `Pinned-Dependencies`.
  - `.github/workflows/security.yml` — consolidated OSS-CLI security stack
    (Semgrep, OSV-Scanner, Trivy, Gitleaks, jscpd, anchore/sbom-action),
    PR + push + weekly cron.
  - `.bestpractices.json` — canonical autofill schema for project
    [12646](https://www.bestpractices.dev/projects/12646), `level: passing`,
    per-criterion `*_status` + `*_justification` fields. ([#47], RAN-58)
  - `SECURITY.md` private-disclosure policy, `CLAUDE.md` operator/agent
    SSoT, README badge row.

### Changed

- **UI**: removed the Logs and Traces views; the Dashboard is the new default
  landing view. ([#98])
- **`internal/ui/dist` is no longer committed** ([#99]). The built UI is
  generated at release time, not stored on `main` — a plain `go build .` now
  serves no SPA at `/`; use `make build` or install a release tag.
- **MCP surface reduced from 21 tools to 7 triage-essential tools** ([#91]).
  Kept: `get_anomaly_timeline`, `get_service_map`, `get_service_health`,
  `root_cause_analysis`, `impact_analysis`, `trace_graph`, `search_logs`.
  Removed clients now receive `unknown tool` RPC errors — see CLAUDE.md
  "MCP Server" for the full keep/cut list and rationale.
- **`LOG_FTS_ENABLED` defaults to `true` on SQLite** ([#91]). FTS5 BM25
  ranking became the default log-search backend on the SQLite path,
  replacing the vectordb TF-IDF dispatch. Operators who need the ~30%
  disk savings can opt out via `LOG_FTS_ENABLED=false` + `POST /api/admin/drop_fts`.
- CI: replaced the deleted central-ops reusable workflow with a local
  `ci.yml` so otelcontext owns its quality gates without relying on an
  external repo. ([#26])
- Post-robustness follow-ups consolidated as a single chore pass over the
  100–200-service work. ([#25])

### Removed

- **`internal/vectordb/` package + `find_similar_logs` MCP tool** ([#91]).
  The TF-IDF semantic-search index added 163 MB steady-state RAM with a
  290 MB peak during FIFO eviction, plus a snapshot loop and DB
  tail-replay goroutine. Log similarity now comes from Drain template
  clustering plus FTS5 BM25 ranking. `data/vectordb.snapshot` is left
  on disk for operators to delete by hand.
- **`graph_snapshots` table + scheduler** ([#91]). The 15-minute
  topology snapshot path (`internal/graphrag/snapshot.go`) wrote ~480
  MB/day to disk for a `get_graph_snapshot` MCP tool nothing in
  production ever called. AutoMigrate no longer creates the table on
  fresh deploys; existing populated tables are left in place
  (`DROP TABLE graph_snapshots; VACUUM;` to reclaim disk).
- **`github.com/RandomCodeSpace/central-ops` Go module dependency** ([#91]).
  Replaced two tiny helpers (`pkg/version.Detect`, `pkg/httputil.CORSMiddleware`)
  with inline equivalents in `main.go` and `internal/mcp/server.go`.
  Build now succeeds against a 100% public module graph.

### Fixed

- **MCP SSE returned HTTP 500** ([#98]). `GET /mcp` failed with
  `SSE not supported` because the metrics middleware's `responseWriter`
  captured the status code and forwarded `Hijack` (for WebSocket) but dropped
  `Flush`, so the SSE handler's `w.(http.Flusher)` assertion failed. Forwarding
  `Flush` restores the `200 text/event-stream` stream and the UI live stream.
- **Dashboard p99 latency shown 1000× too large** ([#98]). `p99_latency` was
  microseconds rendered under an "ms" label (e.g. 4,430,763); converted µs→ms
  at the API view boundary and renamed the field to `p99_latency_ms` to match
  `avg_latency_ms`.
- **MCP console** ([#98]): format the `/mcp` SSE stream into concise lines
  (`graph · N svc · M edges · healthy/degraded/critical`) instead of raw
  JSON-RPC envelopes, and add `15m`/`1h`/`24h` quick presets to the
  `time_range` field (it was a bare input while the datetime fields had them).
- **OOM at ~120 services on SQLite under continuous load** ([#91]). At
  default config the binary did not survive an hour: ingest pipeline
  queue saturation under SQLite WAL contention pinned 0.5–5 GB of
  pending batches, GraphRAG permanent stores grew without TTL, TSDB
  ring buffer multi-GB at default cardinality. The 7-tool surface
  reduction + SQLite-tuned defaults bring steady-state RSS to ~1.8 GB
  with bounded bursts at the 120-service target.
- **MCP**: propagate `cfg.DefaultTenant` to the MCP fallback path so
  tools invoked without an explicit tenant resolve to the configured
  default rather than failing. ([#33], RAN-22)
- **Storage**: disable foreign-key creation during `AutoMigrate` to
  unblock Postgres boot — the schema's relational integrity is enforced
  in application code; gorm's `ALTER TABLE … ADD CONSTRAINT` was racing
  against the multi-tenant tenant_id backfill on first boot. ([#32], RAN-49)
- **UI**: switch the service map to a force-directed layout so nodes
  stop stacking on top of each other in dense graphs. (`adb6c76`)

### Security

- Go stdlib `go.mod` directive `1.25.10` → `1.25.11` ([#98]) — clears two
  stdlib advisories flagged by OSV-Scanner (GO-2026-5037, GO-2026-5039).
- **OSV-Scanner advisory clean-up** ([#91]):
  - `golang.org/x/crypto` v0.50.0 → v0.52.0 (12 advisories: GO-2026-5005..5023, 5033).
  - `golang.org/x/net` v0.53.0 → v0.55.0 (6 advisories: GO-2026-5025..5030).
  - `golang.org/x/sys` v0.43.0 → v0.45.0 (1 advisory: GO-2026-5024).
  - Go stdlib `go.mod` directive 1.25.9 → 1.25.10 (8 stdlib advisories).
  - `brace-expansion` 5.0.5 → 5.0.6 via npm overrides
    (GHSA-jxxr-4gwj-5jf2, CVSS 6.5).
- Adopted the OSS-CLI security stack as the project's continuous
  supply-chain observability surface (Semgrep + OSV-Scanner + Trivy +
  Gitleaks + jscpd + anchore SBOM). High/Critical findings are merge
  gates per `CLAUDE.md`. SARIF results land in the GitHub Security tab
  where supported and are uploaded as workflow artifacts otherwise.
- bestpractices.dev project [12646](https://www.bestpractices.dev/projects/12646)
  declared at `level: passing` via canonical autofill schema. ([#47])

[Unreleased]: https://github.com/RandomCodeSpace/otelcontext/compare/v0.6.1...HEAD
[v0.6.1]: https://github.com/RandomCodeSpace/otelcontext/compare/v0.5.0...v0.6.1
[v0.5.0]: https://github.com/RandomCodeSpace/otelcontext/compare/v0.4.0-beta.1...v0.5.0
[v0.3.0-beta.1]: https://github.com/RandomCodeSpace/otelcontext/compare/v0.2.0-beta.6...v0.3.0-beta.1
[v0.2.0-beta.6]: https://github.com/RandomCodeSpace/otelcontext/compare/v0.0.11-beta.15...v0.2.0-beta.6
[#24]: https://github.com/RandomCodeSpace/otelcontext/pull/24
[#25]: https://github.com/RandomCodeSpace/otelcontext/pull/25
[#26]: https://github.com/RandomCodeSpace/otelcontext/pull/26
[#27]: https://github.com/RandomCodeSpace/otelcontext/pull/27
[#29]: https://github.com/RandomCodeSpace/otelcontext/pull/29
[#30]: https://github.com/RandomCodeSpace/otelcontext/pull/30
[#31]: https://github.com/RandomCodeSpace/otelcontext/pull/31
[#32]: https://github.com/RandomCodeSpace/otelcontext/pull/32
[#33]: https://github.com/RandomCodeSpace/otelcontext/pull/33
[#34]: https://github.com/RandomCodeSpace/otelcontext/pull/34
[#47]: https://github.com/RandomCodeSpace/otelcontext/pull/47
[#91]: https://github.com/RandomCodeSpace/otelcontext/pull/91
[#98]: https://github.com/RandomCodeSpace/otelcontext/pull/98
[#99]: https://github.com/RandomCodeSpace/otelcontext/pull/99
