package topology

import (
	"context"
	"testing"
	"time"

	"github.com/RandomCodeSpace/otelcontext/internal/graphrag"
	"github.com/RandomCodeSpace/otelcontext/internal/storage"
)

func seedAcmeTopologyFixture(t *testing.T) (*storage.Repository, *graphrag.GraphRAG) {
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

func TestLegacyProviderLiveSnapshotTenantIsolation(t *testing.T) {
	repo, g := seedAcmeTopologyFixture(t)

	for _, tc := range []struct {
		name     string
		graphRAG *graphrag.GraphRAG
	}{
		{name: "with_graphrag", graphRAG: g},
		{name: "db_fallback_without_graphrag", graphRAG: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider, err := NewLegacyProvider(repo, tc.graphRAG)
			if err != nil {
				t.Fatalf("NewLegacyProvider: %v", err)
			}

			betaCtx := storage.WithTenantContext(context.Background(), "beta")
			betaSnap, err := provider.Snapshot(betaCtx, Query{})
			if err != nil {
				t.Fatalf("Snapshot(beta): %v", err)
			}
			if betaSnap.Nodes == nil || betaSnap.Edges == nil {
				t.Fatalf("beta snapshot has nil slices: nodes=%v edges=%v", betaSnap.Nodes, betaSnap.Edges)
			}
			if len(betaSnap.Nodes) != 0 || len(betaSnap.Edges) != 0 {
				t.Fatalf("beta received cross-tenant topology: nodes=%+v edges=%+v", betaSnap.Nodes, betaSnap.Edges)
			}

			acmeCtx := storage.WithTenantContext(context.Background(), "acme")
			acmeSnap, err := provider.Snapshot(acmeCtx, Query{})
			if err != nil {
				t.Fatalf("Snapshot(acme): %v", err)
			}
			if len(acmeSnap.Nodes) != 2 || len(acmeSnap.Edges) != 1 {
				t.Fatalf("acme snapshot = %d nodes, %d edges; want 2 nodes, 1 edge", len(acmeSnap.Nodes), len(acmeSnap.Edges))
			}
		})
	}
}
