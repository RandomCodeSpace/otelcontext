package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/RandomCodeSpace/otelcontext/internal/graphrag"
	"github.com/RandomCodeSpace/otelcontext/internal/storage"
	"github.com/RandomCodeSpace/otelcontext/internal/topology"
)

func seedAcmeGraphFixture(t *testing.T) (*storage.Repository, *graphrag.GraphRAG) {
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

func getSystemGraph(t *testing.T, handler http.Handler, tenant string) SystemGraphResponse {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/system/graph", nil)
	req.Header.Set(TenantHeader, tenant)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/system/graph (%s) status = %d, body = %s", tenant, rec.Code, rec.Body.String())
	}
	var resp SystemGraphResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode /api/system/graph (%s): %v", tenant, err)
	}
	return resp
}

func TestSystemGraph_TenantIsolation(t *testing.T) {
	repo, g := seedAcmeGraphFixture(t)
	provider, err := topology.NewLegacyProvider(repo, g)
	if err != nil {
		t.Fatalf("NewLegacyProvider: %v", err)
	}

	for _, tc := range []struct {
		name     string
		provider topology.Provider
		graphRAG *graphrag.GraphRAG
	}{
		{name: "legacy_topology_provider", provider: provider, graphRAG: g},
		{name: "memory_graphrag_to_db_fallback", provider: nil, graphRAG: g},
		{name: "direct_db_fallback", provider: nil, graphRAG: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := NewServer(repo, nil, nil, nil)
			if tc.graphRAG != nil {
				srv.SetGraphRAG(tc.graphRAG)
			}
			if tc.provider != nil {
				srv.SetTopologyProvider(tc.provider)
			}
			handler := TenantMiddleware(nil)(http.HandlerFunc(srv.handleGetSystemGraph))

			// Query acme first to populate the response cache, then beta.
			acme := getSystemGraph(t, handler, "acme")
			if len(acme.Nodes) != 2 || len(acme.Edges) != 1 {
				t.Fatalf("acme graph = %d nodes, %d edges; want 2 nodes, 1 edge", len(acme.Nodes), len(acme.Edges))
			}

			beta := getSystemGraph(t, handler, "beta")
			if len(beta.Nodes) != 0 || len(beta.Edges) != 0 {
				t.Fatalf("beta received cross-tenant graph: nodes=%+v edges=%+v", beta.Nodes, beta.Edges)
			}
			if beta.System.TotalServices != 0 {
				t.Fatalf("beta total_services = %d, want 0", beta.System.TotalServices)
			}

			// Repeat beta to verify the cached response remains empty.
			betaCached := getSystemGraph(t, handler, "beta")
			if len(betaCached.Nodes) != 0 || len(betaCached.Edges) != 0 {
				t.Fatalf("beta cached graph leaked nodes=%+v edges=%+v", betaCached.Nodes, betaCached.Edges)
			}
		})
	}
}
