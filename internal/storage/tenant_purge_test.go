package storage

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func seedPurgeLogs(t *testing.T, repo *Repository, tenant string, n int, ts time.Time) {
	t.Helper()
	logs := make([]Log, n)
	for i := range n {
		logs[i] = Log{
			TenantID:    tenant,
			TraceID:     fmt.Sprintf("trace-%d", i),
			SpanID:      fmt.Sprintf("span-%d", i),
			Severity:    "INFO",
			Body:        fmt.Sprintf("log-%s-%d", tenant, i),
			ServiceName: "svc-" + tenant,
			Timestamp:   ts.Add(time.Duration(i) * time.Millisecond),
		}
	}
	if err := repo.db.CreateInBatches(logs, 500).Error; err != nil {
		t.Fatalf("seedPurgeLogs: %v", err)
	}
}

func seedPurgeTrace(t *testing.T, repo *Repository, tenant, traceID string, traceTS time.Time, spanStartTimes []time.Time) {
	t.Helper()
	tr := Trace{
		TenantID:    tenant,
		TraceID:     traceID,
		ServiceName: "svc-" + tenant,
		Duration:    1000,
		Status:      "STATUS_CODE_OK",
		Timestamp:   traceTS,
	}
	if err := repo.db.Create(&tr).Error; err != nil {
		t.Fatalf("seedPurgeTrace trace: %v", err)
	}
	spans := make([]Span, len(spanStartTimes))
	for i, st := range spanStartTimes {
		spans[i] = Span{
			TenantID:      tenant,
			TraceID:       traceID,
			SpanID:        fmt.Sprintf("%s-span-%d", traceID, i),
			OperationName: "op",
			StartTime:     st,
			EndTime:       st.Add(time.Millisecond),
			Duration:      1000,
			ServiceName:   "svc-" + tenant,
		}
	}
	if len(spans) > 0 {
		if err := repo.db.CreateInBatches(spans, 500).Error; err != nil {
			t.Fatalf("seedPurgeTrace spans: %v", err)
		}
	}
}

func countTenantRows(t *testing.T, repo *Repository, model any, tenant string) int64 {
	t.Helper()
	var n int64
	if err := repo.db.Unscoped().Model(model).Where("tenant_id = ?", tenant).Count(&n).Error; err != nil {
		t.Fatalf("countTenantRows: %v", err)
	}
	return n
}

func TestPurgeTenantLogsBatched_IsolationAndMultipleBatches(t *testing.T) {
	repo := newTestRepo(t)
	now := time.Now().UTC()
	cutoff := now.Add(-7 * 24 * time.Hour)
	oldTime := cutoff.Add(-2 * time.Hour)
	newTime := now.Add(-time.Hour)

	seedPurgeLogs(t, repo, "tenant-a", 7, oldTime)
	seedPurgeLogs(t, repo, "tenant-a", 3, newTime)
	seedPurgeLogs(t, repo, "tenant-b", 5, oldTime)
	seedPurgeLogs(t, repo, "tenant-b", 2, newTime)

	ctx := WithTenantContext(context.Background(), "tenant-a")
	n, err := repo.PurgeTenantLogsBatched(ctx, cutoff, 2, time.Millisecond)
	if err != nil {
		t.Fatalf("PurgeTenantLogsBatched: %v", err)
	}
	if n != 7 {
		t.Fatalf("purged = %d, want 7", n)
	}
	if got := countTenantRows(t, repo, &Log{}, "tenant-a"); got != 3 {
		t.Errorf("tenant-a logs = %d, want 3", got)
	}
	if got := countTenantRows(t, repo, &Log{}, "tenant-b"); got != 7 {
		t.Errorf("tenant-b logs = %d, want 7", got)
	}
}

func TestPurgeTenantTracesBatched_IsolationAndSharedTraceID(t *testing.T) {
	repo := newTestRepo(t)
	now := time.Now().UTC()
	cutoff := now.Add(-7 * 24 * time.Hour)
	oldTime := cutoff.Add(-2 * time.Hour)
	newTime := now.Add(-time.Hour)

	// Shared trace ID old in both tenants.
	seedPurgeTrace(t, repo, "tenant-a", "shared-old", oldTime, []time.Time{oldTime, oldTime.Add(time.Minute)})
	seedPurgeTrace(t, repo, "tenant-b", "shared-old", oldTime, []time.Time{oldTime, oldTime.Add(time.Minute)})

	// Additional old trace in tenant-a so trace deletion crosses multiple batches.
	seedPurgeTrace(t, repo, "tenant-a", "a-old-2", oldTime.Add(-time.Hour), []time.Time{oldTime.Add(-time.Hour)})
	seedPurgeTrace(t, repo, "tenant-a", "a-old-3", oldTime.Add(-2*time.Hour), []time.Time{oldTime.Add(-2 * time.Hour)})

	// Fresh trace with clock-skewed old span in tenant-a must survive.
	seedPurgeTrace(t, repo, "tenant-a", "a-skew", newTime, []time.Time{oldTime})

	// Fresh trace in tenant-b must survive.
	seedPurgeTrace(t, repo, "tenant-b", "b-new", newTime, []time.Time{newTime})

	// Pre-existing expired orphan spans in both tenants, plus a fresh live orphan in tenant-a.
	extraSpans := []Span{
		{TenantID: "tenant-a", TraceID: "a-orphan", SpanID: "ao-1", OperationName: "op", StartTime: oldTime, EndTime: oldTime.Add(time.Millisecond), Duration: 1000, ServiceName: "svc-a"},
		{TenantID: "tenant-a", TraceID: "a-live-orphan", SpanID: "al-1", OperationName: "op", StartTime: newTime, EndTime: newTime.Add(time.Millisecond), Duration: 1000, ServiceName: "svc-a"},
		{TenantID: "tenant-b", TraceID: "b-orphan", SpanID: "bo-1", OperationName: "op", StartTime: oldTime, EndTime: oldTime.Add(time.Millisecond), Duration: 1000, ServiceName: "svc-b"},
	}
	if err := repo.db.Create(&extraSpans).Error; err != nil {
		t.Fatalf("seed extra spans: %v", err)
	}

	ctx := WithTenantContext(context.Background(), "tenant-a")
	n, err := repo.PurgeTenantTracesBatched(ctx, cutoff, 2, time.Millisecond)
	if err != nil {
		t.Fatalf("PurgeTenantTracesBatched: %v", err)
	}
	if n != 3 {
		t.Fatalf("traces purged = %d, want 3", n)
	}

	// tenant-a: only a-skew trace remains; only a-skew span and a-live-orphan span remain.
	if got := countTenantRows(t, repo, &Trace{}, "tenant-a"); got != 1 {
		t.Errorf("tenant-a traces = %d, want 1", got)
	}
	if got := countTenantRows(t, repo, &Span{}, "tenant-a"); got != 2 {
		t.Errorf("tenant-a spans = %d, want 2", got)
	}

	// tenant-b: both traces and all 4 spans untouched.
	if got := countTenantRows(t, repo, &Trace{}, "tenant-b"); got != 2 {
		t.Errorf("tenant-b traces = %d, want 2", got)
	}
	if got := countTenantRows(t, repo, &Span{}, "tenant-b"); got != 4 {
		t.Errorf("tenant-b spans = %d, want 4", got)
	}
}

func assertCancelBetweenBatches(
	t *testing.T,
	repo *Repository,
	model any,
	tenant string,
	total int64,
	run func(ctx context.Context) (int64, error),
) {
	t.Helper()
	ctx, cancel := context.WithCancel(WithTenantContext(context.Background(), tenant))
	defer cancel()

	type result struct {
		n   int64
		err error
	}
	done := make(chan result, 1)
	go func() {
		n, err := run(ctx)
		done <- result{n: n, err: err}
	}()

	// Wait until the first batch commits and releases the SQLite connection.
	deadline := time.Now().Add(2 * time.Second)
	for countTenantRows(t, repo, model, tenant) == total {
		if time.Now().After(deadline) {
			cancel()
			t.Fatal("timed out waiting for first batch to commit")
		}
		time.Sleep(5 * time.Millisecond)
	}

	cancelAt := time.Now()
	cancel()

	var res result
	select {
	case res = <-done:
	case <-time.After(time.Second):
		t.Fatal("batched purge did not return promptly after cancel")
	}

	if !errors.Is(res.err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", res.err)
	}
	if elapsed := time.Since(cancelAt); elapsed > 250*time.Millisecond {
		t.Errorf("return after cancel took %v, expected prompt exit", elapsed)
	}
	if res.n == 0 || res.n >= total {
		t.Errorf("purged = %d, want partial purge (0 < n < %d)", res.n, total)
	}
	if remaining := countTenantRows(t, repo, model, tenant); remaining != total-res.n {
		t.Errorf("remaining = %d, want %d", remaining, total-res.n)
	}
}

func TestPurgeTenantLogsBatched_CancelBetweenBatches(t *testing.T) {
	repo := newTestRepo(t)
	cutoff := time.Now().UTC().Add(-time.Hour)
	seedPurgeLogs(t, repo, "tenant-a", 20, cutoff.Add(-time.Hour))

	assertCancelBetweenBatches(t, repo, &Log{}, "tenant-a", 20, func(ctx context.Context) (int64, error) {
		return repo.PurgeTenantLogsBatched(ctx, cutoff, 2, 120*time.Millisecond)
	})
}

func TestPurgeTenantTracesBatched_CancelBetweenBatches(t *testing.T) {
	repo := newTestRepo(t)
	cutoff := time.Now().UTC().Add(-time.Hour)
	oldTime := cutoff.Add(-time.Hour)

	for i := range 20 {
		ts := oldTime.Add(time.Duration(i) * time.Millisecond)
		seedPurgeTrace(t, repo, "tenant-a", fmt.Sprintf("t-%02d", i), ts, []time.Time{ts})
	}

	assertCancelBetweenBatches(t, repo, &Trace{}, "tenant-a", 20, func(ctx context.Context) (int64, error) {
		return repo.PurgeTenantTracesBatched(ctx, cutoff, 2, 120*time.Millisecond)
	})
}

func TestPurgeTenantSQL_SQLiteOrphanSpanPlan(t *testing.T) {
	repo := newTestRepo(t)
	var plan []struct{ Detail string }
	query := batchedDeleteSQL("sqlite", "spans", tenantExpiredOrphanSpansPredicate)
	if err := repo.db.Raw("EXPLAIN QUERY PLAN "+query, "tenant-a", time.Now().UTC(), 10).Scan(&plan).Error; err != nil {
		t.Fatal(err)
	}
	spans, parents := false, false
	for _, row := range plan {
		if strings.Contains(row.Detail, "SCAN spans") || strings.Contains(row.Detail, "SCAN traces") {
			t.Errorf("unbounded retention scan: %s", row.Detail)
		}
		if strings.Contains(row.Detail, "USE TEMP B-TREE") {
			t.Errorf("retention ordering requires a sort: %s", row.Detail)
		}
		spans = spans || strings.Contains(row.Detail, "idx_spans_tenant_start (tenant_id=? AND start_time<?)")
		parents = parents || strings.Contains(row.Detail, "idx_traces_tenant_trace_id (tenant_id=? AND trace_id=?)")
	}
	if !spans || !parents {
		t.Fatalf("missing tenant span range or parent identity index: %+v", plan)
	}
}
