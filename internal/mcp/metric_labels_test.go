package mcp

import (
	"context"
	"fmt"
	"testing"

	"github.com/RandomCodeSpace/otelcontext/internal/telemetry"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

// The client chooses the tool name, so an unknown name must not make a new series.
func TestUnknownToolNamesShareOneMetricSeries(t *testing.T) {
	calls := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_mcp_tool_calls_total"}, []string{"tool", "status"})
	s := &Server{metrics: &telemetry.Metrics{MCPToolInvocationsTotal: calls}}
	for i := range 100 {
		if res := s.toolHandler(context.Background(), fmt.Sprintf("scan_%d", i), nil); !res.IsError {
			t.Fatal("unknown tool did not return an error")
		}
	}
	if got := testutil.CollectAndCount(calls); got != 1 {
		t.Fatalf("series = %d, want 1", got)
	}
	if got := testutil.ToFloat64(calls.WithLabelValues("unknown", "error")); got != 100 {
		t.Fatalf("unknown tool calls = %v, want 100", got)
	}
}
