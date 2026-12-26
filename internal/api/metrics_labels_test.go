package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"github.com/RandomCodeSpace/otelcontext/internal/ingest"
	"github.com/RandomCodeSpace/otelcontext/internal/realtime"
	"github.com/RandomCodeSpace/otelcontext/internal/telemetry"
	"github.com/RandomCodeSpace/otelcontext/internal/ui"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

func newHTTPTestMetrics(t *testing.T) (*telemetry.Metrics, *prometheus.Registry) {
	t.Helper()
	reg := prometheus.NewRegistry()
	requestsTotal := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "OtelContext_http_requests_total",
		Help: "Total HTTP requests by method, path, and status.",
	}, []string{"method", "path", "status"})
	requestDuration := prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "OtelContext_http_request_duration_seconds",
		Help:    "HTTP request latency in seconds.",
		Buckets: []float64{.001, .005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5},
	}, []string{"method", "path"})
	reg.MustRegister(requestsTotal, requestDuration)
	return &telemetry.Metrics{
		HTTPRequestsTotal:   requestsTotal,
		HTTPRequestDuration: requestDuration,
	}, reg
}

func newFullTestMux(t *testing.T, metrics *telemetry.Metrics) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	ingest.NewHTTPHandler(nil, nil, nil).RegisterRoutes(mux)
	srv := &Server{
		metrics:  metrics,
		hub:      &realtime.Hub{},
		eventHub: &realtime.EventHub{},
	}
	srv.RegisterRoutes(mux)
	mux.Handle("/mcp", http.StripPrefix("/mcp", okHandler()))
	mux.Handle("/mcp/", http.StripPrefix("/mcp", okHandler()))
	if err := ui.RegisterRoutes(mux); err != nil {
		t.Fatalf("ui.RegisterRoutes: %v", err)
	}
	return mux
}

func distinctLabelValues(t *testing.T, reg *prometheus.Registry, metricName, labelName string) []string {
	t.Helper()
	families, err := reg.Gather()
	if err != nil {
		t.Fatalf("reg.Gather: %v", err)
	}
	seen := make(map[string]struct{})
	for _, fam := range families {
		if fam.GetName() != metricName {
			continue
		}
		for _, m := range fam.GetMetric() {
			for _, lp := range m.GetLabel() {
				if lp.GetName() == labelName {
					seen[lp.GetValue()] = struct{}{}
				}
			}
		}
	}
	vals := make([]string, 0, len(seen))
	for v := range seen {
		vals = append(vals, v)
	}
	sort.Strings(vals)
	return vals
}

func TestMetricsMiddleware_BoundsUnknownPathsAndMethods(t *testing.T) {
	metrics, reg := newHTTPTestMetrics(t)
	mux := newFullTestMux(t, metrics)
	h := MetricsMiddleware(metrics, mux, mux)

	const total = 10_000
	oddMethods := []string{"PROPFIND", "PURGE", "MKCOL", "get", "BOGUS"}
	for i := 0; i < total; i++ {
		var target string
		method := http.MethodGet
		switch i % 6 {
		case 0:
			// Short unknown path (<= 20 chars).
			target = fmt.Sprintf("/p%d", i)
		case 1:
			// Long unknown path (> 20 chars).
			target = fmt.Sprintf("/unknown/very-long-scanner-prefix/item-%d", i)
		case 2:
			// Unknown path under /static/.
			target = fmt.Sprintf("/static/missing-%d.js", i)
		case 3:
			// Non-clean path with double slash.
			target = fmt.Sprintf("//x%d", i)
		case 4:
			// Non-clean path with dot-dot segment.
			target = fmt.Sprintf("/a/../x%d", i)
		case 5:
			// Odd HTTP method on unknown path.
			method = oddMethods[i%len(oddMethods)]
			if i%30 == 5 {
				method = fmt.Sprintf("CUSTOM%d", i)
			}
			target = fmt.Sprintf("/odd-%d", i)
		}

		req := httptest.NewRequest(method, target, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
	}

	for _, metricName := range []string{
		"OtelContext_http_requests_total",
		"OtelContext_http_request_duration_seconds",
	} {
		paths := distinctLabelValues(t, reg, metricName, "path")
		if len(paths) != 1 || paths[0] != "other" {
			sample := paths
			if len(sample) > 10 {
				sample = sample[:10]
			}
			t.Errorf("%s path labels count = %d (sample %v), want [\"other\"]", metricName, len(paths), sample)
		}
		methods := distinctLabelValues(t, reg, metricName, "method")
		wantMethods := []string{http.MethodGet, "other"}
		if strings.Join(methods, ",") != strings.Join(wantMethods, ",") {
			sample := methods
			if len(sample) > 10 {
				sample = sample[:10]
			}
			t.Errorf("%s method labels count = %d (sample %v), want %v", metricName, len(methods), sample, wantMethods)
		}
	}

	if got := testutil.CollectAndCount(metrics.HTTPRequestDuration); got != 2 {
		t.Errorf("HTTPRequestDuration series count = %d, want 2 (GET+other on path=other)", got)
	}
}

func TestMetricsMiddleware_BoundsUnknownPathsBehindAuth401(t *testing.T) {
	metrics, reg := newHTTPTestMetrics(t)
	mux := newFullTestMux(t, metrics)
	gated := APIKeyGate("top-secret", "/mcp", mux)
	h := MetricsMiddleware(metrics, mux, gated)

	for i := 0; i < 1000; i++ {
		target := fmt.Sprintf("/api/scan-%d", i)
		if i%2 == 1 {
			target = fmt.Sprintf("/v1/unknown-%d", i)
		}
		req := httptest.NewRequest(http.MethodGet, target, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s: status = %d, want 401", target, rec.Code)
		}
	}

	for _, metricName := range []string{
		"OtelContext_http_requests_total",
		"OtelContext_http_request_duration_seconds",
	} {
		paths := distinctLabelValues(t, reg, metricName, "path")
		if len(paths) != 1 || paths[0] != "other" {
			sample := paths
			if len(sample) > 10 {
				sample = sample[:10]
			}
			t.Errorf("%s path labels behind 401 count = %d (sample %v), want [\"other\"]", metricName, len(paths), sample)
		}
	}

	// Known protected routes still keep their matched route label when auth returns 401.
	for _, tc := range []struct {
		method, target, want string
	}{
		{http.MethodGet, "/api/logs", "/api/logs"},
		{http.MethodGet, "/api/hosts/node-1", "/api/hosts/{host}"},
		{http.MethodPost, "/v1/traces", "/v1/traces"},
		{http.MethodGet, "/mcp", "/mcp"},
		{http.MethodGet, "/mcp/x3", "/mcp/"},
	} {
		m, r := newHTTPTestMetrics(t)
		localMux := newFullTestMux(t, m)
		handler := MetricsMiddleware(m, localMux, APIKeyGate("top-secret", "/mcp", localMux))

		req := httptest.NewRequest(tc.method, tc.target, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s: status = %d, want 401", tc.method, tc.target, rec.Code)
		}
		paths := distinctLabelValues(t, r, "OtelContext_http_requests_total", "path")
		if len(paths) != 1 || paths[0] != tc.want {
			t.Errorf("%s %s (401): path labels = %v, want [%q]", tc.method, tc.target, paths, tc.want)
		}
	}
}

func TestMetricsMiddleware_KnownRouteGoldenLabels(t *testing.T) {
	cases := []struct {
		method string
		target string
		want   string
	}{
		// API routes
		{http.MethodGet, "/api/metadata/services", "/api/metadata/services"},
		{http.MethodGet, "/api/metadata/metrics", "/api/metadata/metrics"},
		{http.MethodGet, "/api/metrics", "/api/metrics"},
		{http.MethodGet, "/api/v1/query", "/api/v1/query"},
		{http.MethodPost, "/api/v1/query", "/api/v1/query"},
		{http.MethodGet, "/api/v1/query_range", "/api/v1/query_range"},
		{http.MethodPost, "/api/v1/query_range", "/api/v1/query_range"},
		{http.MethodGet, "/api/metrics/traffic", "/api/metrics/traffic"},
		{http.MethodGet, "/api/metrics/latency_heatmap", "/api/metrics/latency_heatmap"},
		{http.MethodGet, "/api/metrics/dashboard", "/api/metrics/dashboard"},
		{http.MethodGet, "/api/metrics/service-map", "/api/metrics/service-map"},
		{http.MethodGet, "/api/system/graph", "/api/system/graph"},
		{http.MethodGet, "/api/topology/catalog", "/api/topology/catalog"},
		{http.MethodGet, "/api/topology/graph", "/api/topology/graph"},
		{http.MethodGet, "/api/stats/runtime", "/api/stats/runtime"},
		{http.MethodGet, "/api/hosts", "/api/hosts"},
		{http.MethodGet, "/api/hosts/x", "/api/hosts/{host}"},
		{http.MethodGet, "/api/hosts/x4", "/api/hosts/{host}"},
		{http.MethodGet, "/api/traces", "/api/traces"},
		{http.MethodGet, "/api/traces/0123456789abcdef0123456789abcdef", "/api/traces/{id}"},
		{http.MethodGet, "/api/logs", "/api/logs"},
		{http.MethodHead, "/api/logs", "/api/logs"},
		{http.MethodGet, "/api/logs/context", "/api/logs/context"},
		{http.MethodGet, "/api/logs/123/insight", "/api/logs/{id}/insight"},
		{http.MethodGet, "/api/stats", "/api/stats"},
		{http.MethodGet, "/api/health", "/api/health"},
		{http.MethodGet, "/live", "/live"},
		{http.MethodGet, "/ready", "/ready"},
		{http.MethodGet, "/metrics/prometheus", "/metrics/prometheus"},
		{http.MethodDelete, "/api/admin/purge", "/api/admin/purge"},
		{http.MethodPost, "/api/admin/vacuum", "/api/admin/vacuum"},
		{http.MethodPost, "/api/admin/drop_fts", "/api/admin/drop_fts"},

		// OTLP routes
		{http.MethodPost, "/v1/traces", "/v1/traces"},
		{http.MethodPost, "/v1/logs", "/v1/logs"},
		{http.MethodPost, "/v1/metrics", "/v1/metrics"},

		// MCP routes
		{http.MethodGet, "/mcp", "/mcp"},
		{http.MethodPost, "/mcp", "/mcp"},
		{http.MethodGet, "/mcp/x3", "/mcp/"},

		// WebSocket routes
		{http.MethodGet, "/ws", "/ws"},
		{http.MethodGet, "/ws/health", "/ws/health"},
		{http.MethodGet, "/ws/events", "/ws/events"},

		// UI pages and served static assets
		{http.MethodGet, "/", "/"},
		{http.MethodGet, "/index.html", "/index.html"},
		{http.MethodGet, "/service-map", "/service-map"},
		{http.MethodGet, "/explorer", "/explorer"},
		{http.MethodGet, "/static/app.js", "/static/app.js"},
		{http.MethodGet, "/static/app.css", "/static/app.css"},
		{http.MethodGet, "/static/favicon.svg", "/static/favicon.svg"},
		{http.MethodGet, "/static/geist.woff2", "/static/geist.woff2"},

		// Unknown, non-clean, and unserved paths
		{http.MethodGet, "//x1", "other"},
		{http.MethodGet, "/a/../x2", "other"},
		{http.MethodGet, "//api/logs", "/api/logs"},
		{http.MethodGet, "/a/../api/logs", "/api/logs"},
		{http.MethodGet, "/api/hosts/..", "other"},
		{http.MethodConnect, "//x1", "other"},
		{http.MethodConnect, "/mcp", "/mcp"},
		{http.MethodGet, "/static/index.html", "other"},
		{http.MethodGet, "/static/not-an-asset.js", "other"},
		{http.MethodGet, "/client-only-view", "other"},
	}

	baseMetrics, _ := newHTTPTestMetrics(t)
	mux := newFullTestMux(t, baseMetrics)

	for _, tc := range cases {
		t.Run(tc.method+"_"+tc.target, func(t *testing.T) {
			metrics, reg := newHTTPTestMetrics(t)
			h := MetricsMiddleware(metrics, mux, okHandler())

			req := httptest.NewRequest(tc.method, tc.target, nil)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			for _, metricName := range []string{
				"OtelContext_http_requests_total",
				"OtelContext_http_request_duration_seconds",
			} {
				paths := distinctLabelValues(t, reg, metricName, "path")
				if len(paths) != 1 || paths[0] != tc.want {
					t.Errorf("%s: path labels = %v, want [%q]", metricName, paths, tc.want)
				}
			}
		})
	}
}

func TestMetricsMiddleware_ResolvesPatternBeforeDownstreamRewrite(t *testing.T) {
	metrics, reg := newHTTPTestMetrics(t)
	mux := newFullTestMux(t, metrics)

	// Downstream mutates r.URL.Path in place (stronger than StripPrefix's copy).
	mutating := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.URL.Path = "/rewritten-by-handler"
		w.WriteHeader(http.StatusOK)
	})
	h := MetricsMiddleware(metrics, mux, mutating)
	req := httptest.NewRequest(http.MethodGet, "/mcp/x3", nil)
	h.ServeHTTP(httptest.NewRecorder(), req)

	paths := distinctLabelValues(t, reg, "OtelContext_http_requests_total", "path")
	if len(paths) != 1 || paths[0] != "/mcp/" {
		t.Errorf("mutated request path labels = %v, want [\"/mcp/\"]", paths)
	}

	// Also exercise real mux with StripPrefix on /mcp/x3 and redirects on //x1, /a/../x2.
	metrics2, reg2 := newHTTPTestMetrics(t)
	mux2 := newFullTestMux(t, metrics2)
	h2 := MetricsMiddleware(metrics2, mux2, mux2)
	for _, target := range []string{"/mcp/x3", "//x1", "/a/../x2"} {
		h2.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, target, nil))
	}
	paths2 := distinctLabelValues(t, reg2, "OtelContext_http_requests_total", "path")
	want2 := []string{"/mcp/", "other"}
	if strings.Join(paths2, ",") != strings.Join(want2, ",") {
		t.Errorf("real mux path labels = %v, want %v", paths2, want2)
	}
}

func TestMetricsMiddleware_MethodLabelAllowList(t *testing.T) {
	allowed := []string{
		http.MethodGet,
		http.MethodHead,
		http.MethodPost,
		http.MethodPut,
		http.MethodPatch,
		http.MethodDelete,
		http.MethodOptions,
		http.MethodConnect,
		http.MethodTrace,
	}
	for _, m := range allowed {
		metrics, reg := newHTTPTestMetrics(t)
		h := MetricsMiddleware(metrics, nil, okHandler())
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(m, "/live", nil))
		got := distinctLabelValues(t, reg, "OtelContext_http_requests_total", "method")
		if len(got) != 1 || got[0] != m {
			t.Errorf("method %q: got labels %v, want [%q]", m, got, m)
		}
		gotPaths := distinctLabelValues(t, reg, "OtelContext_http_requests_total", "path")
		if len(gotPaths) != 1 || gotPaths[0] != "other" {
			t.Errorf("nil mux path labels = %v, want [\"other\"]", gotPaths)
		}
	}

	for _, odd := range []string{"PROPFIND", "PURGE", "get", "CUSTOM_TOKEN"} {
		metrics, reg := newHTTPTestMetrics(t)
		h := MetricsMiddleware(metrics, nil, okHandler())
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(odd, "/live", nil))
		got := distinctLabelValues(t, reg, "OtelContext_http_requests_total", "method")
		if len(got) != 1 || got[0] != "other" {
			t.Errorf("odd method %q: got labels %v, want [\"other\"]", odd, got)
		}
	}
}

func TestRateLimiter_1000DistinctForwardedForThrottledAsOneClient(t *testing.T) {
	rl := NewRateLimiter(1)
	h := rl.Middleware(okHandler())

	var allowed, throttled int
	for i := 0; i < 1000; i++ {
		req := httptest.NewRequest(http.MethodGet, "/api/logs", nil)
		req.RemoteAddr = "192.0.2.10:54321"
		req.Header.Set("X-Forwarded-For", fmt.Sprintf("198.51.%d.%d", i/256, i%256))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		switch rec.Code {
		case http.StatusOK:
			allowed++
		case http.StatusTooManyRequests:
			throttled++
		default:
			t.Fatalf("request %d: unexpected status %d", i, rec.Code)
		}
	}

	rl.mu.Lock()
	clientCount := len(rl.clients)
	rl.mu.Unlock()
	if clientCount != 1 {
		t.Fatalf("rate limiter bucket count = %d, want 1", clientCount)
	}
	if allowed < 1 || allowed > 2 || throttled != 1000-allowed {
		t.Fatalf("allowed=%d throttled=%d, expected single-client throttling", allowed, throttled)
	}
}
