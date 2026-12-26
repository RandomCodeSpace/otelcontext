package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/RandomCodeSpace/otelcontext/internal/graphrag"
	"github.com/RandomCodeSpace/otelcontext/internal/graphrag/graphragtest"
	"github.com/RandomCodeSpace/otelcontext/internal/topology"
)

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
	repo, g := graphragtest.SeedAcme(t)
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
