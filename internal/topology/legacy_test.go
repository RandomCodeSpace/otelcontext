package topology

import (
	"context"
	"testing"

	"github.com/RandomCodeSpace/otelcontext/internal/graphrag"
	"github.com/RandomCodeSpace/otelcontext/internal/graphrag/graphragtest"
	"github.com/RandomCodeSpace/otelcontext/internal/storage"
)

func TestLegacyProviderLiveSnapshotTenantIsolation(t *testing.T) {
	repo, g := graphragtest.SeedAcme(t)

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
