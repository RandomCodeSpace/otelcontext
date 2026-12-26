package realtime_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/RandomCodeSpace/otelcontext/internal/api"
	"github.com/RandomCodeSpace/otelcontext/internal/graphrag"
	"github.com/RandomCodeSpace/otelcontext/internal/realtime"
	"github.com/RandomCodeSpace/otelcontext/internal/storage"
	"github.com/RandomCodeSpace/otelcontext/internal/topology"
	"github.com/coder/websocket"
)

func readLiveSnapshot(t *testing.T, conn *websocket.Conn, within time.Duration) realtime.LiveSnapshot {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), within)
	defer cancel()
	_, msg, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read live snapshot: %v", err)
	}
	var snap realtime.LiveSnapshot
	if err := json.Unmarshal(msg, &snap); err != nil {
		t.Fatalf("decode live snapshot: %v (%s)", err, msg)
	}
	if snap.Type != "live_snapshot" {
		t.Fatalf("message type = %q, want live_snapshot (%s)", snap.Type, msg)
	}
	return snap
}

func TestEventHub_LiveSnapshotTenantIsolation(t *testing.T) {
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
	traces := []storage.Trace{
		{
			TenantID:    "acme",
			TraceID:     "acme-trace-1",
			ServiceName: "acme-gateway",
			Duration:    10_000,
			Status:      "STATUS_CODE_OK",
			Timestamp:   now,
		},
	}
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
	waitFor(t, func() bool { return len(g.ServiceMap(acmeCtx, 0)) >= 2 })

	provider, err := topology.NewLegacyProvider(repo, g)
	if err != nil {
		t.Fatalf("NewLegacyProvider: %v", err)
	}

	hub := realtime.NewEventHub(repo, nil, nil)
	hub.SetTopologyProvider(provider)
	hubCtx, hubCancel := context.WithCancel(context.Background())
	go hub.Start(hubCtx, time.Hour, time.Hour)
	t.Cleanup(func() {
		hubCancel()
		hub.Stop()
	})

	auth := keyAuth(t, map[string]string{"acme-key": "acme", "beta-key": "beta"})
	url := gatedServer(t, api.WSGateOptions{Auth: auth, DefaultTenant: "default"}, hub.HandleWebSocket)

	betaConn, _, err := dialKey(t, url, "beta-key")
	if err != nil {
		t.Fatalf("beta dial: %v", err)
	}
	betaSnap := readLiveSnapshot(t, betaConn, 3*time.Second)
	if betaSnap.ServiceMap == nil {
		t.Fatal("beta live snapshot missing service_map")
	}
	if len(betaSnap.ServiceMap.Nodes) != 0 || len(betaSnap.ServiceMap.Edges) != 0 {
		t.Fatalf("beta live snapshot leaked topology: nodes=%+v edges=%+v", betaSnap.ServiceMap.Nodes, betaSnap.ServiceMap.Edges)
	}
	if betaSnap.Dashboard == nil || betaSnap.Dashboard.TotalTraces != 0 {
		t.Fatalf("beta live snapshot leaked dashboard stats: %+v", betaSnap.Dashboard)
	}

	acmeConn, _, err := dialKey(t, url, "acme-key")
	if err != nil {
		t.Fatalf("acme dial: %v", err)
	}
	acmeSnap := readLiveSnapshot(t, acmeConn, 3*time.Second)
	if acmeSnap.ServiceMap == nil || len(acmeSnap.ServiceMap.Nodes) != 2 || len(acmeSnap.ServiceMap.Edges) != 1 {
		t.Fatalf("acme live snapshot service_map = %+v, want 2 nodes and 1 edge", acmeSnap.ServiceMap)
	}
	if acmeSnap.Dashboard == nil || acmeSnap.Dashboard.TotalTraces != 1 {
		t.Fatalf("acme live snapshot dashboard = %+v, want 1 trace", acmeSnap.Dashboard)
	}
}
