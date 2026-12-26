package api

import (
	"bufio"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/RandomCodeSpace/otelcontext/internal/telemetry"
)

// responseWriter wraps http.ResponseWriter to capture the status code.
type responseWriter struct {
	http.ResponseWriter
	statusCode int
}

func wrapResponseWriter(w http.ResponseWriter) *responseWriter {
	return &responseWriter{ResponseWriter: w, statusCode: http.StatusOK}
}

func (rw *responseWriter) WriteHeader(code int) {
	rw.statusCode = code
	rw.ResponseWriter.WriteHeader(code)
}

// Hijack implements http.Hijacker so WebSocket upgrades work through the middleware.
func (rw *responseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return rw.ResponseWriter.(http.Hijacker).Hijack()
}

// Flush implements http.Flusher so SSE streams (the MCP GET endpoint) can push
// events through the middleware. Embedding the http.ResponseWriter interface
// drops Flush from the method set, so without this the MCP SSE handler's
// w.(http.Flusher) assertion fails and it returns "SSE not supported".
func (rw *responseWriter) Flush() {
	if f, ok := rw.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

const otherLabel = "other"

// MetricsMiddleware records OtelContext_http_requests_total and OtelContext_http_request_duration_seconds
// for every HTTP request using bounded method and route-pattern labels.
func MetricsMiddleware(metrics *telemetry.Metrics, mux *http.ServeMux, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Resolve labels before next runs so downstream URL rewrites (such as StripPrefix)
		// or early rejections (such as 401 from auth) cannot alter or hide the matched route.
		method := normalizeMethod(r.Method)
		path := routePatternLabel(mux, r)

		start := time.Now()
		rw := wrapResponseWriter(w)
		next.ServeHTTP(rw, r)
		duration := time.Since(start).Seconds()

		status := strconv.Itoa(rw.statusCode)

		metrics.HTTPRequestsTotal.WithLabelValues(method, path, status).Inc()
		metrics.HTTPRequestDuration.WithLabelValues(method, path).Observe(duration)
	})
}

// routePatternLabel maps a request to its registered ServeMux route pattern so
// Prometheus path cardinality stays bounded to known routes plus "other".
func routePatternLabel(mux *http.ServeMux, r *http.Request) string {
	if mux == nil {
		return otherLabel
	}
	_, pattern := mux.Handler(r)
	if pattern == "" {
		return otherLabel
	}
	// Strip the optional method prefix ("GET /api/logs" -> "/api/logs").
	if !strings.HasPrefix(pattern, "/") {
		if i := strings.IndexAny(pattern, " \t"); i >= 0 {
			pattern = strings.TrimLeft(pattern[i+1:], " \t")
		}
	}
	switch pattern {
	case "", "/":
		return otherLabel
	case "/{$}":
		return "/"
	default:
		return pattern
	}
}

// normalizeMethod limits the HTTP method label to standard RFC 9110 methods.
func normalizeMethod(method string) string {
	switch method {
	case http.MethodGet,
		http.MethodHead,
		http.MethodPost,
		http.MethodPut,
		http.MethodPatch,
		http.MethodDelete,
		http.MethodOptions,
		http.MethodConnect,
		http.MethodTrace:
		return method
	default:
		return otherLabel
	}
}
