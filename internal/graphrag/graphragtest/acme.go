// Package graphragtest holds GraphRAG fixtures that tests of several packages use.
package graphragtest

import (
	"context"
	"testing"
	"time"

	"github.com/RandomCodeSpace/otelcontext/internal/graphrag"
	"github.com/RandomCodeSpace/otelcontext/internal/storage"
)

// SeedAcme returns a repository and a running GraphRAG that hold one trace of
// tenant "acme": acme-gateway calls acme-orders. No other tenant has data.
func SeedAcme(t *testing.T) (*storage.Repository, *graphrag.GraphRAG) {
	t.Helper()

	db, err := storage.NewDatabase("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("NewDatabase: %v", err)
	}
	if err := storage.AutoMigrateModels(db, "sqlite"); err != nil {
		t.Fatalf("AutoMigrateModels: %v", err)
	}
	if err := graphrag.AutoMigrateGraphRAG(db); err != nil {
		t.Fatalf("AutoMigrateGraphRAG: %v", err)
	}
	repo := storage.NewRepositoryFromDB(db, "sqlite")
	t.Cleanup(func() { _ = repo.Close() })

	now := time.Now().UTC().Add(-time.Minute)
	spans := []storage.Span{
		{
			TenantID:      "acme",
			TraceID:       "acme-trace-1",
			SpanID:        "acme-span-root",
			ServiceName:   "acme-gateway",
			OperationName: "GET /orders",
			Status:        "STATUS_CODE_OK",
			StartTime:     now,
			EndTime:       now.Add(10 * time.Millisecond),
			Duration:      10_000,
		},
		{
			TenantID:      "acme",
			TraceID:       "acme-trace-1",
			SpanID:        "acme-span-child",
			ParentSpanID:  "acme-span-root",
			ServiceName:   "acme-orders",
			OperationName: "POST /charge",
			Status:        "STATUS_CODE_OK",
			StartTime:     now.Add(time.Millisecond),
			EndTime:       now.Add(5 * time.Millisecond),
			Duration:      4_000,
		},
	}
	traces := []storage.Trace{{
		TenantID:    "acme",
		TraceID:     "acme-trace-1",
		ServiceName: "acme-gateway",
		Duration:    10_000,
		Status:      "STATUS_CODE_OK",
		Timestamp:   now,
	}}
	if err := repo.BatchCreateTraces(traces); err != nil {
		t.Fatalf("BatchCreateTraces: %v", err)
	}
	if err := repo.BatchCreateSpans(spans); err != nil {
		t.Fatalf("BatchCreateSpans: %v", err)
	}

	cfg := graphrag.DefaultConfig()
	cfg.WorkerCount = 2
	cfg.RefreshEvery = 24 * time.Hour
	cfg.SnapshotEvery = 24 * time.Hour
	cfg.AnomalyEvery = 24 * time.Hour
	g := graphrag.New(repo, nil, nil, cfg)
	gCtx, gCancel := context.WithCancel(context.Background())
	g.Start(gCtx)
	t.Cleanup(func() {
		g.Stop()
		gCancel()
	})
	for _, s := range spans {
		g.OnSpanIngested(s)
	}

	acmeCtx := storage.WithTenantContext(context.Background(), "acme")
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if len(g.ServiceMap(acmeCtx, 0)) >= 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := len(g.ServiceMap(acmeCtx, 0)); got < 2 {
		t.Fatalf("GraphRAG did not ingest acme spans: got %d services", got)
	}

	return repo, g
}
