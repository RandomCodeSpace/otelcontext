package ingest

import (
	"bytes"
	"context"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RandomCodeSpace/otelcontext/internal/config"
	"github.com/RandomCodeSpace/otelcontext/internal/storage"
	"github.com/RandomCodeSpace/otelcontext/internal/telemetry"
	"github.com/RandomCodeSpace/otelcontext/internal/tsdb"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	collogspb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	colmetricspb "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	metricspb "go.opentelemetry.io/proto/otlp/metrics/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	spb "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/grpc/codes"
	grpcstatus "google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

func newNilResourceTestRepo(t *testing.T) *storage.Repository {
	t.Helper()
	db, err := storage.NewDatabase("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("NewDatabase: %v", err)
	}
	if err := storage.AutoMigrateModels(db, "sqlite"); err != nil {
		t.Fatalf("AutoMigrateModels: %v", err)
	}
	return storage.NewRepositoryFromDB(db, "sqlite")
}

// newPanicCounterMetrics creates a Metrics instance with only
// PanicsRecoveredTotal registered on a local registry to avoid global
// Prometheus collector collisions across tests.
func newPanicCounterMetrics(t *testing.T) *telemetry.Metrics {
	t.Helper()
	reg := prometheus.NewRegistry()
	counter := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "test_otlp_panics_recovered_total",
		Help: "test",
	}, []string{"subsystem"})
	reg.MustRegister(counter)
	return &telemetry.Metrics{PanicsRecoveredTotal: counter}
}

func panicCounterValue(t *testing.T, m *telemetry.Metrics, subsystem string) float64 {
	t.Helper()
	var dm dto.Metric
	if err := m.PanicsRecoveredTotal.WithLabelValues(subsystem).Write(&dm); err != nil {
		t.Fatalf("PanicsRecoveredTotal.Write: %v", err)
	}
	return dm.GetCounter().GetValue()
}

func nilResourceTraceReq(traceByte, spanByte byte) *coltracepb.ExportTraceServiceRequest {
	now := uint64(time.Now().UnixNano())
	return &coltracepb.ExportTraceServiceRequest{
		ResourceSpans: []*tracepb.ResourceSpans{{
			// Resource intentionally omitted (spec-legal in OTLP).
			ScopeSpans: []*tracepb.ScopeSpans{{
				Spans: []*tracepb.Span{{
					TraceId:           bytes.Repeat([]byte{traceByte}, 16),
					SpanId:            bytes.Repeat([]byte{spanByte}, 8),
					Name:              "nil-resource-op",
					StartTimeUnixNano: now,
					EndTimeUnixNano:   now + uint64(time.Millisecond),
					// Status intentionally omitted.
				}},
			}},
		}},
	}
}

func nilResourceLogsReq(body string) *collogspb.ExportLogsServiceRequest {
	return &collogspb.ExportLogsServiceRequest{
		ResourceLogs: []*logspb.ResourceLogs{{
			// Resource intentionally omitted (spec-legal in OTLP).
			ScopeLogs: []*logspb.ScopeLogs{{
				LogRecords: []*logspb.LogRecord{{
					TimeUnixNano:   uint64(time.Now().UnixNano()),
					SeverityText:   "INFO",
					SeverityNumber: logspb.SeverityNumber_SEVERITY_NUMBER_INFO,
					Body: &commonpb.AnyValue{
						Value: &commonpb.AnyValue_StringValue{StringValue: body},
					},
				}},
			}},
		}},
	}
}

func nilResourceMetricsReq() *colmetricspb.ExportMetricsServiceRequest {
	now := uint64(time.Now().UnixNano())
	return &colmetricspb.ExportMetricsServiceRequest{
		ResourceMetrics: []*metricspb.ResourceMetrics{{
			// Resource intentionally omitted (spec-legal in OTLP).
			ScopeMetrics: []*metricspb.ScopeMetrics{{
				Metrics: []*metricspb.Metric{{
					Name: "nil.resource.gauge",
					Data: &metricspb.Metric_Gauge{Gauge: &metricspb.Gauge{
						DataPoints: []*metricspb.NumberDataPoint{{
							TimeUnixNano: now,
							Value:        &metricspb.NumberDataPoint_AsDouble{AsDouble: 3.5},
							Attributes: []*commonpb.KeyValue{{
								Key: "optional_nil_val",
								// Value intentionally omitted.
							}},
						}},
					}},
				}},
			}},
		}},
	}
}

func TestExportNilResource_GRPC(t *testing.T) {
	cfg := &config.Config{IngestMinSeverity: "DEBUG"}

	t.Run("traces", func(t *testing.T) {
		repo := newNilResourceTestRepo(t)
		srv := NewTraceServer(repo, nil, cfg)

		req := nilResourceTraceReq(0xA1, 0x11)
		if _, err := srv.Export(context.Background(), req); err != nil {
			t.Fatalf("TraceServer.Export with nil resource: %v", err)
		}

		traceIDHex := hex.EncodeToString(bytes.Repeat([]byte{0xA1}, 16))
		tr, err := repo.GetTrace(context.Background(), traceIDHex)
		if err != nil {
			t.Fatalf("GetTrace: %v", err)
		}
		if tr.ServiceName != "unknown-service" {
			t.Fatalf("trace ServiceName = %q, want %q", tr.ServiceName, "unknown-service")
		}
		if len(tr.Spans) != 1 {
			t.Fatalf("stored spans = %d, want 1", len(tr.Spans))
		}
		if tr.Spans[0].ServiceName != "unknown-service" {
			t.Fatalf("span ServiceName = %q, want %q", tr.Spans[0].ServiceName, "unknown-service")
		}
	})

	t.Run("logs", func(t *testing.T) {
		repo := newNilResourceTestRepo(t)
		srv := NewLogsServer(repo, nil, cfg)

		req := nilResourceLogsReq("log without resource")
		if _, err := srv.Export(context.Background(), req); err != nil {
			t.Fatalf("LogsServer.Export with nil resource: %v", err)
		}

		logs, err := repo.GetRecentLogs(context.Background(), 10)
		if err != nil {
			t.Fatalf("GetRecentLogs: %v", err)
		}
		if len(logs) != 1 {
			t.Fatalf("stored logs = %d, want 1", len(logs))
		}
		if logs[0].ServiceName != "unknown-service" {
			t.Fatalf("log ServiceName = %q, want %q", logs[0].ServiceName, "unknown-service")
		}
	})

	t.Run("metrics", func(t *testing.T) {
		repo := newNilResourceTestRepo(t)
		srv := NewMetricsServer(repo, nil, nil, cfg)
		var got []tsdb.RawMetric
		srv.SetMetricCallback(func(m tsdb.RawMetric) {
			got = append(got, m)
		})

		req := nilResourceMetricsReq()
		if _, err := srv.Export(context.Background(), req); err != nil {
			t.Fatalf("MetricsServer.Export with nil resource: %v", err)
		}
		if len(got) != 1 {
			t.Fatalf("metric callbacks = %d, want 1", len(got))
		}
		if got[0].ServiceName != "unknown-service" {
			t.Fatalf("metric ServiceName = %q, want %q", got[0].ServiceName, "unknown-service")
		}
	})

	t.Run("nil_requests", func(t *testing.T) {
		repo := newNilResourceTestRepo(t)
		if _, err := NewTraceServer(repo, nil, cfg).Export(context.Background(), nil); err != nil {
			t.Fatalf("TraceServer.Export(nil): %v", err)
		}
		if _, err := NewLogsServer(repo, nil, cfg).Export(context.Background(), nil); err != nil {
			t.Fatalf("LogsServer.Export(nil): %v", err)
		}
		if _, err := NewMetricsServer(repo, nil, nil, cfg).Export(context.Background(), nil); err != nil {
			t.Fatalf("MetricsServer.Export(nil): %v", err)
		}
	})
}

func TestExportNilResource_HTTP(t *testing.T) {
	t.Run("traces", func(t *testing.T) {
		h := newE2EHarness(t)
		body, err := proto.Marshal(nilResourceTraceReq(0xB2, 0x22))
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		resp := postBody(t, h.server.URL+"/v1/traces", contentTypeProtobuf, "", body)
		rb := readAllAndClose(t, resp)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, body = %q", resp.StatusCode, rb)
		}

		traceIDHex := hex.EncodeToString(bytes.Repeat([]byte{0xB2}, 16))
		tr, err := h.repo.GetTrace(context.Background(), traceIDHex)
		if err != nil {
			t.Fatalf("GetTrace: %v", err)
		}
		if tr.ServiceName != "unknown-service" {
			t.Fatalf("trace ServiceName = %q, want %q", tr.ServiceName, "unknown-service")
		}
		if len(tr.Spans) != 1 || tr.Spans[0].ServiceName != "unknown-service" {
			t.Fatalf("unexpected spans: %+v", tr.Spans)
		}
	})

	t.Run("logs", func(t *testing.T) {
		h := newE2EHarness(t)
		body, err := proto.Marshal(nilResourceLogsReq("http log without resource"))
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		resp := postBody(t, h.server.URL+"/v1/logs", contentTypeProtobuf, "", body)
		rb := readAllAndClose(t, resp)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, body = %q", resp.StatusCode, rb)
		}

		logs, err := h.repo.GetRecentLogs(context.Background(), 10)
		if err != nil {
			t.Fatalf("GetRecentLogs: %v", err)
		}
		if len(logs) != 1 || logs[0].ServiceName != "unknown-service" {
			t.Fatalf("unexpected logs: %+v", logs)
		}
	})

	t.Run("metrics", func(t *testing.T) {
		h := newE2EHarness(t)
		body, err := proto.Marshal(nilResourceMetricsReq())
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		resp := postBody(t, h.server.URL+"/v1/metrics", contentTypeProtobuf, "", body)
		rb := readAllAndClose(t, resp)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, body = %q", resp.StatusCode, rb)
		}
		if h.metricCalls.Load() != 1 {
			t.Fatalf("metric callbacks = %d, want 1", h.metricCalls.Load())
		}
		raw, ok := h.lastMetric.Load().(tsdb.RawMetric)
		if !ok || raw.ServiceName != "unknown-service" {
			t.Fatalf("metric ServiceName = %q, want %q", raw.ServiceName, "unknown-service")
		}
	})
}

func TestTraceExport_PanicRecovery(t *testing.T) {
	repo := newNilResourceTestRepo(t)
	metrics := newPanicCounterMetrics(t)
	cfg := &config.Config{IngestMinSeverity: "DEBUG"}
	srv := NewTraceServer(repo, metrics, cfg)

	policy := NewExemplarPolicy(ExemplarConfig{LatencyThresholdMs: 500})
	srv.SetExemplarPolicy(policy)

	ts := time.Unix(1_700_000_000, 0).UTC()
	now := uint64(ts.UnixNano())
	panicSpanID := bytes.Repeat([]byte{0x22}, 8)
	panicSpanIDHex := hex.EncodeToString(panicSpanID)

	srv.SetTopologyObserver(func(_, _, spanID, _, _ string) {
		if spanID == panicSpanIDHex {
			panic("secret-trace-panic-value")
		}
	})

	// Resource 0 completes and reserves exemplar bytes.
	// Resource 1 reserves exemplar bytes on its first span, then panics on its
	// second span. Both reservations must be released and nothing persisted.
	req := &coltracepb.ExportTraceServiceRequest{
		ResourceSpans: []*tracepb.ResourceSpans{
			{
				Resource: &resourcepb.Resource{
					Attributes: []*commonpb.KeyValue{{
						Key:   "service.name",
						Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: "svc-ok"}},
					}},
				},
				ScopeSpans: []*tracepb.ScopeSpans{{
					Spans: []*tracepb.Span{{
						TraceId:           bytes.Repeat([]byte{0xA1}, 16),
						SpanId:            bytes.Repeat([]byte{0x10}, 8),
						Name:              "ok-span",
						StartTimeUnixNano: now,
						EndTimeUnixNano:   now + uint64(time.Millisecond),
						Status:            &tracepb.Status{Code: tracepb.Status_STATUS_CODE_ERROR},
					}},
				}},
			},
			{
				Resource: &resourcepb.Resource{
					Attributes: []*commonpb.KeyValue{{
						Key:   "service.name",
						Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: "svc-panic"}},
					}},
				},
				ScopeSpans: []*tracepb.ScopeSpans{{
					Spans: []*tracepb.Span{
						{
							TraceId:           bytes.Repeat([]byte{0xA2}, 16),
							SpanId:            bytes.Repeat([]byte{0x11}, 8),
							Name:              "reserved-before-panic",
							StartTimeUnixNano: now,
							EndTimeUnixNano:   now + uint64(time.Millisecond),
							Status:            &tracepb.Status{Code: tracepb.Status_STATUS_CODE_ERROR},
						},
						{
							TraceId:           bytes.Repeat([]byte{0xA2}, 16),
							SpanId:            panicSpanID,
							Name:              "triggers-panic",
							StartTimeUnixNano: now,
							EndTimeUnixNano:   now + uint64(time.Millisecond),
							Status:            &tracepb.Status{Code: tracepb.Status_STATUS_CODE_ERROR},
						},
					},
				}},
			},
		},
	}

	resp, err := srv.Export(context.Background(), req)
	if err == nil {
		t.Fatal("expected error from panicking trace Export, got nil")
	}
	if resp != nil {
		t.Fatalf("expected nil response on error, got %+v", resp)
	}
	if got := grpcstatus.Code(err); got != codes.Internal {
		t.Fatalf("gRPC status code = %v, want %v", got, codes.Internal)
	}
	if strings.Contains(err.Error(), "secret-trace-panic-value") || strings.Contains(err.Error(), "goroutine ") {
		t.Fatalf("error leaked panic details: %q", err.Error())
	}
	if got := panicCounterValue(t, metrics, "otlp_export"); got != 1 {
		t.Fatalf("PanicsRecoveredTotal{otlp_export} = %v, want 1", got)
	}

	traces, err := repo.RecentTraces(context.Background(), 10)
	if err != nil {
		t.Fatalf("RecentTraces: %v", err)
	}
	if len(traces) != 0 {
		t.Fatalf("expected 0 stored traces after panic, got %d", len(traces))
	}
	logs, err := repo.GetRecentLogs(context.Background(), 10)
	if err != nil {
		t.Fatalf("GetRecentLogs: %v", err)
	}
	if len(logs) != 0 {
		t.Fatalf("expected 0 stored logs after panic, got %d", len(logs))
	}

	if committed, reserved := policy.WindowBytes(ts); committed != 0 || reserved != 0 {
		t.Fatalf("window bytes after trace panic: committed=%d reserved=%d, want 0/0", committed, reserved)
	}
	for _, svc := range []string{"svc-ok", "svc-panic"} {
		if committed, reserved := policy.ServiceWindowBytes(storage.DefaultTenantID, svc, ts); committed != 0 || reserved != 0 {
			t.Fatalf("service %s window bytes: committed=%d reserved=%d, want 0/0", svc, committed, reserved)
		}
	}

	// Verify HTTP OTLP handler surfaces the error as 500 without leaking panic details.
	mux := http.NewServeMux()
	NewHTTPHandler(srv, NewLogsServer(repo, nil, cfg), NewMetricsServer(repo, nil, nil, cfg)).RegisterRoutes(mux)
	httpSrv := httptest.NewServer(mux)
	t.Cleanup(httpSrv.Close)

	body, err := proto.Marshal(req)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	httpResp := postBody(t, httpSrv.URL+"/v1/traces", contentTypeProtobuf, "", body)
	rb := readAllAndClose(t, httpResp)
	if httpResp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("HTTP status = %d, want 500", httpResp.StatusCode)
	}
	var st spb.Status
	if err := proto.Unmarshal(rb, &st); err != nil {
		t.Fatalf("unmarshal error status: %v", err)
	}
	if strings.Contains(st.Message, "secret-trace-panic-value") || strings.Contains(st.Message, "goroutine ") {
		t.Fatalf("HTTP error leaked panic details: %q", st.Message)
	}
	if got := panicCounterValue(t, metrics, "otlp_export"); got != 2 {
		t.Fatalf("PanicsRecoveredTotal{otlp_export} = %v, want 2", got)
	}
	if committed, reserved := policy.WindowBytes(ts); committed != 0 || reserved != 0 {
		t.Fatalf("window bytes after HTTP trace panic: committed=%d reserved=%d, want 0/0", committed, reserved)
	}
}

func TestLogsExport_PanicRecovery(t *testing.T) {
	repo := newNilResourceTestRepo(t)
	metrics := newPanicCounterMetrics(t)
	cfg := &config.Config{IngestMinSeverity: "DEBUG"}
	srv := NewLogsServer(repo, metrics, cfg)

	policy := NewExemplarPolicy(ExemplarConfig{LatencyThresholdMs: 500})
	srv.SetExemplarPolicy(policy)

	ts := time.Unix(1_700_000_000, 0).UTC()
	now := uint64(ts.UnixNano())

	// Resource 0 completes and reserves exemplar bytes.
	// Resource 1 reserves exemplar bytes in its first ScopeLogs, then hits a
	// nil ScopeLogs element (which passes sanitizeLogsRequest via GetLogRecords)
	// and panics inside the errgroup closure.
	req := &collogspb.ExportLogsServiceRequest{
		ResourceLogs: []*logspb.ResourceLogs{
			{
				Resource: &resourcepb.Resource{
					Attributes: []*commonpb.KeyValue{{
						Key:   "service.name",
						Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: "svc-ok"}},
					}},
				},
				ScopeLogs: []*logspb.ScopeLogs{{
					LogRecords: []*logspb.LogRecord{{
						TimeUnixNano:   now,
						SeverityText:   "ERROR",
						SeverityNumber: logspb.SeverityNumber_SEVERITY_NUMBER_ERROR,
						Body:           &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: "ok error log"}},
					}},
				}},
			},
			{
				Resource: &resourcepb.Resource{
					Attributes: []*commonpb.KeyValue{{
						Key:   "service.name",
						Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: "svc-panic"}},
					}},
				},
				ScopeLogs: []*logspb.ScopeLogs{
					{
						LogRecords: []*logspb.LogRecord{{
							TimeUnixNano:   now,
							SeverityText:   "ERROR",
							SeverityNumber: logspb.SeverityNumber_SEVERITY_NUMBER_ERROR,
							Body:           &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: "reserved before panic"}},
						}},
					},
					nil,
				},
			},
		},
	}

	resp, err := srv.Export(context.Background(), req)
	if err == nil {
		t.Fatal("expected error from panicking logs Export, got nil")
	}
	if resp != nil {
		t.Fatalf("expected nil response on error, got %+v", resp)
	}
	if got := grpcstatus.Code(err); got != codes.Internal {
		t.Fatalf("gRPC status code = %v, want %v", got, codes.Internal)
	}
	if strings.Contains(err.Error(), "nil pointer") || strings.Contains(err.Error(), "runtime error") || strings.Contains(err.Error(), "goroutine ") {
		t.Fatalf("error leaked panic details: %q", err.Error())
	}
	if got := panicCounterValue(t, metrics, "otlp_export"); got != 1 {
		t.Fatalf("PanicsRecoveredTotal{otlp_export} = %v, want 1", got)
	}

	logs, err := repo.GetRecentLogs(context.Background(), 10)
	if err != nil {
		t.Fatalf("GetRecentLogs: %v", err)
	}
	if len(logs) != 0 {
		t.Fatalf("expected 0 stored logs after panic, got %d", len(logs))
	}

	if committed, reserved := policy.WindowBytes(ts); committed != 0 || reserved != 0 {
		t.Fatalf("window bytes after log panic: committed=%d reserved=%d, want 0/0", committed, reserved)
	}
	for _, svc := range []string{"svc-ok", "svc-panic"} {
		if committed, reserved := policy.ServiceWindowBytes(storage.DefaultTenantID, svc, ts); committed != 0 || reserved != 0 {
			t.Fatalf("service %s window bytes: committed=%d reserved=%d, want 0/0", svc, committed, reserved)
		}
	}
}

// panickingExemplarMetrics injects a panic on the second eligible log so the
// HTTP /v1/logs path can be exercised end-to-end with wire protobuf encoding.
type panickingExemplarMetrics struct {
	noopExemplarMetrics
	calls atomic.Int64
}

func (m *panickingExemplarMetrics) RecordExemplarEligible(signal, class string) {
	if signal == "logs" && m.calls.Add(1) == 2 {
		panic("secret-log-panic-value")
	}
}

func TestLogsExport_HTTPPanicRecovery(t *testing.T) {
	repo := newNilResourceTestRepo(t)
	metrics := newPanicCounterMetrics(t)
	cfg := &config.Config{IngestMinSeverity: "DEBUG"}
	srv := NewLogsServer(repo, metrics, cfg)

	policy := NewExemplarPolicy(ExemplarConfig{
		LatencyThresholdMs: 500,
		Metrics:            &panickingExemplarMetrics{},
	})
	srv.SetExemplarPolicy(policy)

	ts := time.Unix(1_700_000_000, 0).UTC()
	now := uint64(ts.UnixNano())
	req := &collogspb.ExportLogsServiceRequest{
		ResourceLogs: []*logspb.ResourceLogs{{
			Resource: &resourcepb.Resource{
				Attributes: []*commonpb.KeyValue{{
					Key:   "service.name",
					Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: "svc-http-panic"}},
				}},
			},
			ScopeLogs: []*logspb.ScopeLogs{{
				LogRecords: []*logspb.LogRecord{
					{
						TimeUnixNano:   now,
						SeverityText:   "ERROR",
						SeverityNumber: logspb.SeverityNumber_SEVERITY_NUMBER_ERROR,
						Body:           &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: "first reserved log"}},
					},
					{
						TimeUnixNano:   now,
						SeverityText:   "ERROR",
						SeverityNumber: logspb.SeverityNumber_SEVERITY_NUMBER_ERROR,
						Body:           &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: "second panics"}},
					},
				},
			}},
		}},
	}

	mux := http.NewServeMux()
	NewHTTPHandler(NewTraceServer(repo, nil, cfg), srv, NewMetricsServer(repo, nil, nil, cfg)).RegisterRoutes(mux)
	httpSrv := httptest.NewServer(mux)
	t.Cleanup(httpSrv.Close)

	body, err := proto.Marshal(req)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	httpResp := postBody(t, httpSrv.URL+"/v1/logs", contentTypeProtobuf, "", body)
	rb := readAllAndClose(t, httpResp)
	if httpResp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("HTTP status = %d, want 500", httpResp.StatusCode)
	}
	var st spb.Status
	if err := proto.Unmarshal(rb, &st); err != nil {
		t.Fatalf("unmarshal error status: %v", err)
	}
	if strings.Contains(st.Message, "secret-log-panic-value") || strings.Contains(st.Message, "goroutine ") {
		t.Fatalf("HTTP error leaked panic details: %q", st.Message)
	}
	if got := panicCounterValue(t, metrics, "otlp_export"); got != 1 {
		t.Fatalf("PanicsRecoveredTotal{otlp_export} = %v, want 1", got)
	}
	logs, err := repo.GetRecentLogs(context.Background(), 10)
	if err != nil {
		t.Fatalf("GetRecentLogs: %v", err)
	}
	if len(logs) != 0 {
		t.Fatalf("expected 0 stored logs after HTTP panic, got %d", len(logs))
	}
	if committed, reserved := policy.WindowBytes(ts); committed != 0 || reserved != 0 {
		t.Fatalf("window bytes after HTTP log panic: committed=%d reserved=%d, want 0/0", committed, reserved)
	}
}
