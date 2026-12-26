package mcp

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/RandomCodeSpace/otelcontext/internal/graphrag"
	"github.com/RandomCodeSpace/otelcontext/internal/storage"
	"github.com/RandomCodeSpace/otelcontext/internal/topology"
)

func seedAcmeMCPFixture(t *testing.T) (*storage.Repository, *graphrag.GraphRAG, *topology.LegacyProvider) {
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

	provider, err := topology.NewLegacyProvider(repo, g)
	if err != nil {
		t.Fatalf("NewLegacyProvider: %v", err)
	}
	return repo, g, provider
}

func TestMCP_GetServiceMap_EmptyTenantIsolation(t *testing.T) {
	repo, g, provider := seedAcmeMCPFixture(t)

	for _, tc := range []struct {
		name     string
		graphRAG *graphrag.GraphRAG
	}{
		{name: "with_graphrag_and_legacy_provider", graphRAG: g},
		{name: "legacy_provider_snapshot_path", graphRAG: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := New("", repo, nil, provider)
			if tc.graphRAG != nil {
				srv.SetGraphRAG(tc.graphRAG)
			}
			ts := httptest.NewServer(srv.Handler())
			t.Cleanup(ts.Close)

			acmeRes, acmeBody := callTool(t, ts, "acme", "get_service_map", nil)
			if acmeRes.IsError || len(acmeRes.Content) == 0 {
				t.Fatalf("acme get_service_map failed: %+v", acmeRes)
			}
			var acmeEntries []graphrag.ServiceMapEntry
			if err := json.Unmarshal([]byte(acmeRes.Content[0].Text), &acmeEntries); err != nil {
				t.Fatalf("decode acme service map: %v (%s)", err, acmeBody)
			}
			if len(acmeEntries) != 2 {
				t.Fatalf("acme service map entries = %d, want 2 (%s)", len(acmeEntries), acmeBody)
			}

			betaRes, betaBody := callTool(t, ts, "beta", "get_service_map", nil)
			if betaRes.IsError || len(betaRes.Content) == 0 {
				t.Fatalf("beta get_service_map failed: %+v", betaRes)
			}
			var betaEntries []graphrag.ServiceMapEntry
			if err := json.Unmarshal([]byte(betaRes.Content[0].Text), &betaEntries); err != nil {
				t.Fatalf("decode beta service map: %v (%s)", err, betaBody)
			}
			if len(betaEntries) != 0 {
				t.Fatalf("beta received cross-tenant service map: %s", betaBody)
			}
			if strings.Contains(betaBody, "acme-") {
				t.Fatalf("beta response leaked acme service name: %s", betaBody)
			}
		})
	}

	// Verify SSE topology notification through LegacyProvider is also isolated.
	srv := New("", repo, nil, provider)
	srv.SetGraphRAG(g)
	betaCtx := storage.WithTenantContext(context.Background(), "beta")
	betaNotif, _, ok := srv.topologyNotification(betaCtx, topology.Identity{}, false)
	if !ok {
		t.Fatal("expected beta topology notification")
	}
	if strings.Contains(betaNotif, "acme-") {
		t.Fatalf("beta SSE topology notification leaked acme service: %s", betaNotif)
	}

	acmeCtx := storage.WithTenantContext(context.Background(), "acme")
	acmeNotif, _, ok := srv.topologyNotification(acmeCtx, topology.Identity{}, false)
	if !ok {
		t.Fatal("expected acme topology notification")
	}
	if !strings.Contains(acmeNotif, "acme-gateway") || !strings.Contains(acmeNotif, "acme-orders") {
		t.Fatalf("acme SSE topology notification missing services: %s", acmeNotif)
	}
}
