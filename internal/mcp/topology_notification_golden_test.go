package mcp

import (
	"context"
	"testing"
	"time"

	"github.com/RandomCodeSpace/otelcontext/internal/latency"
	"github.com/RandomCodeSpace/otelcontext/internal/topology"
)

// The notification is a wire contract: its field names, field order and zero
// values must not change.
func TestTopologyNotificationGolden(t *testing.T) {
	end := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	provider := &fakeMCPTopologyProvider{
		epoch: "boot-a",
		snapshot: topology.Snapshot{
			Nodes: []topology.Node{
				{
					Name: "gateway", TotalTraces: 40, ErrorCount: 4, AvgLatencyMs: 12.5,
					RequestRateRPS: 1.5, ErrorRate: 0.1, P99LatencyMs: 99.25, SpanCount: 40,
					HealthScore: 0.5, Status: "critical", Alerts: []string{"error rate above 5%"},
					LatencyProvenance: &latency.Provenance{P99: &latency.Percentile{
						Status: latency.StatusMeasured, Method: "test", SampleCount: 40, LowSample: true,
					}},
				},
				{Name: "orders"},
			},
			Edges: []topology.Edge{
				{Source: "gateway", Target: "orders", CallCount: 7, AvgLatencyMs: 3.5, ErrorRate: 0.25, Status: "degraded"},
				{Source: "orders", Target: "gateway"},
			},
			Meta: topology.Metadata{Start: end.Add(-time.Minute), End: end, Coverage: "full"},
		},
	}
	provider.revision.Store(7)

	got, _, ok := New("default", nil, nil, provider).topologyNotification(context.Background(), topology.Identity{}, false)
	if !ok {
		t.Fatal("no notification")
	}
	const want = `{"jsonrpc":"2.0","method":"notifications/resources/updated","params":{"data":"{\"Nodes\":{\"gateway\":{\"Name\":\"gateway\",\"HealthScore\":0.5,\"Status\":\"critical\",\"RequestRateRPS\":1.5,\"ErrorRate\":0.1,\"AvgLatencyMs\":12.5,\"P99LatencyMs\":99.25,\"latency_provenance\":{\"p99\":{\"status\":\"measured\",\"method\":\"test\",\"sample_count\":40,\"low_sample\":true}},\"SpanCount\":40,\"LogErrorCount\":0,\"Alerts\":[\"error rate above 5%\"]},\"orders\":{\"Name\":\"orders\",\"HealthScore\":0,\"Status\":\"\",\"RequestRateRPS\":0,\"ErrorRate\":0,\"AvgLatencyMs\":0,\"P99LatencyMs\":0,\"SpanCount\":0,\"LogErrorCount\":0,\"Alerts\":[]}},\"Edges\":[{\"Source\":\"gateway\",\"Target\":\"orders\",\"CallCount\":7,\"AvgLatencyMs\":3.5,\"ErrorRate\":0.25,\"Status\":\"degraded\"},{\"Source\":\"orders\",\"Target\":\"gateway\",\"CallCount\":0,\"AvgLatencyMs\":0,\"ErrorRate\":0,\"Status\":\"\"}],\"UpdatedAt\":\"2026-01-02T03:04:05Z\",\"source\":\"aggregate\",\"start\":\"2026-01-02T03:03:05Z\",\"end\":\"2026-01-02T03:04:05Z\",\"coverage\":\"full\",\"epoch\":\"boot-a\",\"revision\":7,\"identity_coverage\":{\"trace_points\":0,\"edge_points\":0,\"metric_points\":0,\"log_points\":0},\"reset\":true}","uri":"OtelContext://system/graph"}}`
	if got != want {
		t.Errorf("notification changed\n got: %s\nwant: %s", got, want)
	}
}
