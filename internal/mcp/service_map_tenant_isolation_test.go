package mcp

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RandomCodeSpace/otelcontext/internal/graphrag"
	"github.com/RandomCodeSpace/otelcontext/internal/graphrag/graphragtest"
	"github.com/RandomCodeSpace/otelcontext/internal/storage"
	"github.com/RandomCodeSpace/otelcontext/internal/topology"
)

func TestMCP_GetServiceMap_EmptyTenantIsolation(t *testing.T) {
	repo, g := graphragtest.SeedAcme(t)
	provider, err := topology.NewLegacyProvider(repo, g)
	if err != nil {
		t.Fatalf("NewLegacyProvider: %v", err)
	}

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
