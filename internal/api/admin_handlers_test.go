package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/RandomCodeSpace/otelcontext/internal/storage"
)

// newAPITestRepoWithFTS builds a fresh in-memory SQLite Repository with the
// FTS5 schema provisioned. Caller must have already set LOG_FTS_ENABLED=true
// before calling — otherwise the migrate path skips the FTS5 setup.
func newAPITestRepoWithFTS(t *testing.T) *storage.Repository {
	t.Helper()
	db, err := storage.NewDatabase("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("NewDatabase: %v", err)
	}
	if err := storage.AutoMigrateModels(db, "sqlite"); err != nil {
		t.Fatalf("AutoMigrateModels: %v", err)
	}
	repo := storage.NewRepositoryFromDB(db, "sqlite")
	t.Cleanup(func() { _ = repo.Close() })
	return repo
}

// TestHandleDropFTS_Reclaims verifies that the admin endpoint drops the
// FTS5 virtual table + triggers and returns reclaimed_bytes >= 0.
//
// Test starts with LOG_FTS_ENABLED=true so the in-memory repo provisions
// the FTS5 schema, then flips the flag off so handleDropFTS will accept
// the call (it refuses while the flag is still on).
func TestHandleDropFTS_Reclaims(t *testing.T) {
	t.Setenv("LOG_FTS_ENABLED", "true")
	repo := newAPITestRepoWithFTS(t)
	// Seed a few rows so the FTS5 index has content (and reclaimable pages).
	for i := range 50 {
		_ = repo.DB().Create(&storage.Log{
			TenantID:    "default",
			Severity:    "ERROR",
			Body:        strings.Repeat("payload-", i+1),
			ServiceName: "svc",
		})
	}
	// Switch off so the handler accepts the drop request.
	t.Setenv("LOG_FTS_ENABLED", "false")

	srv := &Server{repo: repo}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/admin/drop_fts", srv.handleDropFTS)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/admin/drop_fts", nil)
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d body=%q", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v body=%q", err, rec.Body.String())
	}
	if _, ok := body["reclaimed_bytes"]; !ok {
		t.Fatalf("response missing reclaimed_bytes: %v", body)
	}
	// Verify the FTS5 table is gone — querying it must error.
	if err := repo.DB().Exec("SELECT 1 FROM logs_fts LIMIT 1").Error; err == nil {
		t.Fatal("logs_fts should be dropped but still queryable")
	}
}

// TestHandleDropFTS_RefusesWhenEnabled verifies the safety gate: the
// endpoint refuses (405) if LOG_FTS_ENABLED is currently truthy, because
// dropping the triggers mid-operation would silently break FTS5 sync.
func TestHandleDropFTS_RefusesWhenEnabled(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value *string
	}{
		{name: "unset defaults on"},
		{name: "explicit true", value: stringPtrAPI("true")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("LOG_FTS_ENABLED", "")
			if tc.value == nil {
				if err := os.Unsetenv("LOG_FTS_ENABLED"); err != nil {
					t.Fatalf("unset LOG_FTS_ENABLED: %v", err)
				}
			} else {
				t.Setenv("LOG_FTS_ENABLED", *tc.value)
			}
			repo := newAPITestRepoWithFTS(t)
			srv := &Server{repo: repo}
			mux := http.NewServeMux()
			mux.HandleFunc("POST /api/admin/drop_fts", srv.handleDropFTS)
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/admin/drop_fts", nil)
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusMethodNotAllowed {
				t.Fatalf("want 405 with FTS enabled, got %d body=%q", rec.Code, rec.Body.String())
			}
			if err := repo.DB().Exec("SELECT 1 FROM logs_fts LIMIT 1").Error; err != nil {
				t.Fatalf("logs_fts should remain queryable when refused: %v", err)
			}
		})
	}
}

func stringPtrAPI(v string) *string { return &v }

func TestHandlePurge_TenantScoped(t *testing.T) {
	t.Setenv("LOG_FTS_ENABLED", "true")
	repo := newAPITestRepoWithFTS(t)

	now := time.Now().UTC()
	oldTime := now.Add(-10 * 24 * time.Hour)
	newTime := now.Add(-1 * time.Hour)

	logs := []storage.Log{
		{TenantID: "tenant-a", TraceID: "shared-trace-old", Severity: "INFO", Body: "a old 1", ServiceName: "svc-a", Timestamp: oldTime},
		{TenantID: "tenant-a", TraceID: "a-trace-old", Severity: "ERROR", Body: "a old 2", ServiceName: "svc-a", Timestamp: oldTime.Add(-time.Hour)},
		{TenantID: "tenant-a", TraceID: "a-trace-new", Severity: "INFO", Body: "a new 1", ServiceName: "svc-a", Timestamp: newTime},
		{TenantID: "tenant-b", TraceID: "shared-trace-old", Severity: "INFO", Body: "b old 1", ServiceName: "svc-b", Timestamp: oldTime},
		{TenantID: "tenant-b", TraceID: "b-trace-new", Severity: "INFO", Body: "b new 1", ServiceName: "svc-b", Timestamp: newTime},
	}
	if err := repo.DB().Create(&logs).Error; err != nil {
		t.Fatalf("seed logs: %v", err)
	}

	traces := []storage.Trace{
		{TenantID: "tenant-a", TraceID: "shared-trace-old", ServiceName: "svc-a", Duration: 100, Status: "STATUS_CODE_OK", Timestamp: oldTime},
		{TenantID: "tenant-a", TraceID: "a-trace-old", ServiceName: "svc-a", Duration: 100, Status: "STATUS_CODE_OK", Timestamp: oldTime.Add(-time.Hour)},
		{TenantID: "tenant-a", TraceID: "a-trace-new", ServiceName: "svc-a", Duration: 100, Status: "STATUS_CODE_OK", Timestamp: newTime},
		{TenantID: "tenant-b", TraceID: "shared-trace-old", ServiceName: "svc-b", Duration: 100, Status: "STATUS_CODE_OK", Timestamp: oldTime},
		{TenantID: "tenant-b", TraceID: "b-trace-new", ServiceName: "svc-b", Duration: 100, Status: "STATUS_CODE_OK", Timestamp: newTime},
	}
	if err := repo.DB().Create(&traces).Error; err != nil {
		t.Fatalf("seed traces: %v", err)
	}

	spans := []storage.Span{
		{TenantID: "tenant-a", TraceID: "shared-trace-old", SpanID: "s-a-1", OperationName: "op", StartTime: oldTime, EndTime: oldTime.Add(time.Millisecond), Duration: 1000, ServiceName: "svc-a"},
		{TenantID: "tenant-a", TraceID: "a-trace-old", SpanID: "s-a-2", OperationName: "op", StartTime: oldTime, EndTime: oldTime.Add(time.Millisecond), Duration: 1000, ServiceName: "svc-a"},
		{TenantID: "tenant-a", TraceID: "a-trace-new", SpanID: "s-a-3", OperationName: "op", StartTime: newTime, EndTime: newTime.Add(time.Millisecond), Duration: 1000, ServiceName: "svc-a"},
		{TenantID: "tenant-a", TraceID: "a-orphan-old", SpanID: "s-a-4", OperationName: "op", StartTime: oldTime, EndTime: oldTime.Add(time.Millisecond), Duration: 1000, ServiceName: "svc-a"},
		{TenantID: "tenant-b", TraceID: "shared-trace-old", SpanID: "s-b-1", OperationName: "op", StartTime: oldTime, EndTime: oldTime.Add(time.Millisecond), Duration: 1000, ServiceName: "svc-b"},
		{TenantID: "tenant-b", TraceID: "b-trace-new", SpanID: "s-b-2", OperationName: "op", StartTime: newTime, EndTime: newTime.Add(time.Millisecond), Duration: 1000, ServiceName: "svc-b"},
		{TenantID: "tenant-b", TraceID: "b-orphan-old", SpanID: "s-b-3", OperationName: "op", StartTime: oldTime, EndTime: oldTime.Add(time.Millisecond), Duration: 1000, ServiceName: "svc-b"},
	}
	if err := repo.DB().Create(&spans).Error; err != nil {
		t.Fatalf("seed spans: %v", err)
	}

	srv := &Server{repo: repo}
	mux := http.NewServeMux()
	mux.HandleFunc("DELETE /api/admin/purge", srv.handlePurge)

	req := httptest.NewRequest(http.MethodDelete, "/api/admin/purge?days=7", nil)
	req = req.WithContext(storage.WithTenantContext(req.Context(), "tenant-a"))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d body=%q", rec.Code, rec.Body.String())
	}

	var resp struct {
		LogsPurged   int64     `json:"logs_purged"`
		TracesPurged int64     `json:"traces_purged"`
		Cutoff       time.Time `json:"cutoff"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v body=%q", err, rec.Body.String())
	}
	if resp.LogsPurged != 2 {
		t.Errorf("logs_purged = %d, want 2", resp.LogsPurged)
	}
	if resp.TracesPurged != 2 {
		t.Errorf("traces_purged = %d, want 2", resp.TracesPurged)
	}
	if resp.Cutoff.IsZero() {
		t.Error("cutoff is zero")
	}

	countFor := func(model any, tenant string) int64 {
		t.Helper()
		var n int64
		if err := repo.DB().Unscoped().Model(model).Where("tenant_id = ?", tenant).Count(&n).Error; err != nil {
			t.Fatalf("count: %v", err)
		}
		return n
	}

	if got := countFor(&storage.Log{}, "tenant-a"); got != 1 {
		t.Errorf("tenant-a remaining logs = %d, want 1", got)
	}
	if got := countFor(&storage.Trace{}, "tenant-a"); got != 1 {
		t.Errorf("tenant-a remaining traces = %d, want 1", got)
	}
	if got := countFor(&storage.Span{}, "tenant-a"); got != 1 {
		t.Errorf("tenant-a remaining spans = %d, want 1", got)
	}

	if got := countFor(&storage.Log{}, "tenant-b"); got != 2 {
		t.Errorf("tenant-b remaining logs = %d, want 2", got)
	}
	if got := countFor(&storage.Trace{}, "tenant-b"); got != 2 {
		t.Errorf("tenant-b remaining traces = %d, want 2", got)
	}
	if got := countFor(&storage.Span{}, "tenant-b"); got != 3 {
		t.Errorf("tenant-b remaining spans = %d, want 3", got)
	}
}

func TestHandlePurge_CancelledContext(t *testing.T) {
	t.Setenv("LOG_FTS_ENABLED", "true")
	repo := newAPITestRepoWithFTS(t)

	oldTime := time.Now().UTC().Add(-10 * 24 * time.Hour)
	if err := repo.DB().Create(&storage.Log{
		TenantID: "tenant-a", TraceID: "t-1", Severity: "INFO", Body: "old", ServiceName: "svc", Timestamp: oldTime,
	}).Error; err != nil {
		t.Fatalf("seed log: %v", err)
	}
	if err := repo.DB().Create(&storage.Trace{
		TenantID: "tenant-a", TraceID: "t-1", ServiceName: "svc", Duration: 100, Status: "STATUS_CODE_OK", Timestamp: oldTime,
	}).Error; err != nil {
		t.Fatalf("seed trace: %v", err)
	}
	if err := repo.DB().Create(&storage.Span{
		TenantID: "tenant-a", TraceID: "t-1", SpanID: "s-1", OperationName: "op", StartTime: oldTime, EndTime: oldTime.Add(time.Millisecond), Duration: 1000, ServiceName: "svc",
	}).Error; err != nil {
		t.Fatalf("seed span: %v", err)
	}

	srv := &Server{repo: repo}
	mux := http.NewServeMux()
	mux.HandleFunc("DELETE /api/admin/purge", srv.handlePurge)

	ctx, cancel := context.WithCancel(storage.WithTenantContext(context.Background(), "tenant-a"))
	cancel()
	req := httptest.NewRequest(http.MethodDelete, "/api/admin/purge?days=7", nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code == http.StatusInternalServerError {
		t.Errorf("cancelled request returned 500 body=%q", rec.Body.String())
	}
	if rec.Body.Len() != 0 {
		t.Errorf("cancelled request wrote body=%q, want empty", rec.Body.String())
	}

	var logCount, traceCount, spanCount int64
	repo.DB().Unscoped().Model(&storage.Log{}).Count(&logCount)
	repo.DB().Unscoped().Model(&storage.Trace{}).Count(&traceCount)
	repo.DB().Unscoped().Model(&storage.Span{}).Count(&spanCount)
	if logCount != 1 || traceCount != 1 || spanCount != 1 {
		t.Errorf("cancelled purge deleted rows: logs=%d traces=%d spans=%d, want 1/1/1", logCount, traceCount, spanCount)
	}
}
