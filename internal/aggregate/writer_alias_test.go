package aggregate

import (
	"context"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// waitForSubmissions waits until at least want submissions are queued in
// w.submissions so a held commit releases onto a deterministic coalesced batch.
func waitForSubmissions(t *testing.T, w *Writer, want int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for len(w.submissions) < want {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %d queued submissions, got %d", want, len(w.submissions))
		}
		runtime.Gosched()
	}
}

func TestWriterCoalescingDoesNotInflateTopology(t *testing.T) {
	const (
		callers = 8
		tenant  = "acme"
		service = "checkout"
		op      = "POST /pay"
	)

	now := time.Unix(3_000_000, 0).UTC()
	clock := newClock(now)
	base := newTestStore(t)
	eng := newTestEngine(t, clock, nil)

	firstStarted := make(chan struct{})
	release := make(chan struct{})
	var firstOnce sync.Once
	var maxBatchDeltaCount atomic.Uint64

	hooked := &hookStore{Store: base}
	hooked.beforeCommit = func(b *GroupBatch) {
		for _, row := range b.Deltas {
			if row.Delta == nil {
				continue
			}
			for {
				prev := maxBatchDeltaCount.Load()
				if row.Delta.Count <= prev || maxBatchDeltaCount.CompareAndSwap(prev, row.Delta.Count) {
					break
				}
			}
		}
		firstOnce.Do(func() {
			close(firstStarted)
			<-release
		})
	}

	w := newTestWriter(t, hooked, eng, clock, WriterConfig{
		CoalesceWindow: 50 * time.Millisecond,
		MaxBatchDeltas: callers - 1,
	})

	applyOne := func(durMicros float64) error {
		r := eng.NewReducer(now)
		r.ReduceSpan(SpanInput{
			Tenant:         tenant,
			Service:        service,
			SpanName:       op,
			SpanKind:       2, // SERVER
			StatusCode:     1, // OK
			Root:           true,
			Timestamp:      now,
			DurationMicros: durMicros,
		})
		_, err := eng.ApplyReducerErr(r)
		return err
	}

	errs := make([]error, callers)
	var wg sync.WaitGroup

	// Start caller 0 first to park inside the initial commit.
	wg.Add(1)
	go func() {
		defer wg.Done()
		errs[0] = applyOne(100)
	}()
	<-firstStarted

	// Queue the remaining callers behind the in-flight commit so they coalesce.
	for i := 1; i < callers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = applyOne(float64(100 + i*50))
		}(i)
	}
	waitForSubmissions(t, w, callers-1)
	close(release)
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("caller %d: ApplyReducerErr: %v", i, err)
		}
	}

	commits := hooked.commits.Load()
	if commits >= callers {
		t.Fatalf("commits = %d for %d callers; expected coalescing", commits, callers)
	}
	if maxCount := maxBatchDeltaCount.Load(); maxCount <= 1 {
		t.Fatalf("max pre-merged delta count = %d; expected > 1 to prove coalescing", maxCount)
	}

	dash, err := eng.QueryDashboard(context.Background(), Query{
		Tenant: tenant,
		Start:  now.Add(-30 * time.Minute),
		End:    now.Add(time.Minute),
	})
	if err != nil {
		t.Fatalf("QueryDashboard: %v", err)
	}
	if dash.SpanCount != callers {
		t.Fatalf("QueryDashboard.SpanCount = %d, want %d", dash.SpanCount, callers)
	}

	topo := eng.TopologySnapshot(tenant)
	var topoSvcSpans, topoSvcDurCount uint64
	for _, svc := range topo.Services {
		for _, win := range svc.Windows {
			topoSvcSpans += win.Count
			topoSvcDurCount += win.DurationCount
		}
	}
	var topoOpSpans, topoOpDurCount uint64
	for _, o := range topo.Operations {
		for _, win := range o.Windows {
			topoOpSpans += win.Count
			topoOpDurCount += win.DurationCount
		}
	}
	if topoSvcSpans != callers || topoSvcSpans != uint64(dash.SpanCount) {
		t.Errorf("topology service span count = %d, want %d (QueryDashboard = %d)", topoSvcSpans, callers, dash.SpanCount)
	}
	if topoSvcDurCount != callers {
		t.Errorf("topology service duration count = %d, want %d", topoSvcDurCount, callers)
	}
	if topoOpSpans != callers || topoOpSpans != uint64(dash.SpanCount) {
		t.Errorf("topology operation span count = %d, want %d (QueryDashboard = %d)", topoOpSpans, callers, dash.SpanCount)
	}
	if topoOpDurCount != callers {
		t.Errorf("topology operation duration count = %d, want %d", topoOpDurCount, callers)
	}

	// Verify shard and durable store totals agree on count and duration count.
	snap := eng.Snapshot()
	var shardSpans, shardDurCount uint64
	for _, win := range snap.Windows {
		for key, d := range win.Series {
			if key.Signal != SignalTraceOp {
				continue
			}
			shardSpans += d.Count
			shardDurCount += d.DurationCount
		}
	}
	if shardSpans != callers || shardDurCount != callers {
		t.Errorf("shard totals = (spans=%d, durCount=%d), want (%d, %d)", shardSpans, shardDurCount, callers, callers)
	}

	rows, err := base.ReplayMutable(0)
	if err != nil {
		t.Fatalf("ReplayMutable: %v", err)
	}
	var storeSpans, storeDurCount uint64
	for _, row := range rows {
		storeSpans += row.Delta.Count
		storeDurCount += row.Delta.DurationCount
	}
	if storeSpans != callers || storeDurCount != callers {
		t.Errorf("store totals = (spans=%d, durCount=%d), want (%d, %d)", storeSpans, storeDurCount, callers, callers)
	}
}

func TestWriterCoalescingPreservesSubmittedDeltas(t *testing.T) {
	const callers = 8

	now := time.Unix(3_000_000, 0).UTC()
	clock := newClock(now)
	base := newTestStore(t)
	eng := newTestEngine(t, clock, nil)

	firstStarted := make(chan struct{})
	release := make(chan struct{})
	var firstOnce sync.Once
	var maxSharedCount atomic.Uint64

	hooked := &hookStore{Store: base}
	hooked.beforeCommit = func(b *GroupBatch) {
		for _, row := range b.Deltas {
			if row.Delta == nil {
				continue
			}
			for {
				prev := maxSharedCount.Load()
				if row.Delta.Count <= prev || maxSharedCount.CompareAndSwap(prev, row.Delta.Count) {
					break
				}
			}
		}
		firstOnce.Do(func() {
			close(firstStarted)
			<-release
		})
	}

	// Each submission sends 2 deltas: one shared series and one unique series.
	w := newTestWriter(t, hooked, eng, clock, WriterConfig{
		CoalesceWindow: 50 * time.Millisecond,
		MaxBatchDeltas: (callers - 1) * 2,
	})

	window := WindowStart(now)
	sharedKey := SeriesWindowKey{Key: storeKey(1), WindowStart: window}

	type deltaSnapshot struct {
		count       uint64
		errCount    uint64
		reqCount    uint64
		durCount    uint64
		durSum      float64
		durMin      float64
		durMax      float64
		sketchCount uint64
	}
	capture := func(d *AggregateDelta) deltaSnapshot {
		var skCount uint64
		if d.Sketch != nil {
			skCount = d.Sketch.Count()
		}
		return deltaSnapshot{
			count:       d.Count,
			errCount:    d.ErrorCount,
			reqCount:    d.RequestCount,
			durCount:    d.DurationCount,
			durSum:      d.DurationSum,
			durMin:      d.DurationMin,
			durMax:      d.DurationMax,
			sketchCount: skCount,
		}
	}

	submitted := make([]DeltaMap, callers)
	wantShared := make([]deltaSnapshot, callers)
	wantUnique := make([]deltaSnapshot, callers)
	uniqueKeys := make([]SeriesWindowKey, callers)
	for i := 0; i < callers; i++ {
		shared := &AggregateDelta{}
		shared.ObserveSpan(float64(100+i*25), i%2 == 0, true)

		unique := &AggregateDelta{}
		unique.ObserveSpan(float64(500+i*10), false, true)
		uk := SeriesWindowKey{Key: storeKey(uint32(100 + i)), WindowStart: window}
		uniqueKeys[i] = uk

		submitted[i] = DeltaMap{
			sharedKey: shared,
			uk:        unique,
		}
		wantShared[i] = capture(shared)
		wantUnique[i] = capture(unique)
	}

	errs := make([]error, callers)
	var wg sync.WaitGroup

	wg.Add(1)
	go func() {
		defer wg.Done()
		_, errs[0] = eng.ApplyDeltasErr(submitted[0])
	}()
	<-firstStarted

	for i := 1; i < callers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = eng.ApplyDeltasErr(submitted[i])
		}(i)
	}
	waitForSubmissions(t, w, callers-1)
	close(release)
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("caller %d: ApplyDeltasErr: %v", i, err)
		}
	}
	if maxSharedCount.Load() <= 1 {
		t.Fatalf("max merged count = %d; expected > 1 to prove coalescing", maxSharedCount.Load())
	}

	for i := 0; i < callers; i++ {
		if got := capture(submitted[i][sharedKey]); got != wantShared[i] {
			t.Errorf("caller %d shared delta mutated: got %+v, want %+v", i, got, wantShared[i])
		}
		if got := capture(submitted[i][uniqueKeys[i]]); got != wantUnique[i] {
			t.Errorf("caller %d unique delta mutated: got %+v, want %+v", i, got, wantUnique[i])
		}
	}

	// Confirm the committed totals match the sum of all submissions.
	snap := eng.Snapshot()
	if got, _ := snap.Totals(SignalTraceOp); got != callers*2 {
		t.Errorf("shard total count = %d, want %d", got, callers*2)
	}
	var sharedDelta *AggregateDelta
	for _, win := range snap.Windows {
		if d, ok := win.Series[sharedKey.Key]; ok {
			sharedDelta = d
		}
	}
	if sharedDelta == nil {
		t.Fatal("shared series missing from engine snapshot")
	}
	if sharedDelta.Count != callers || sharedDelta.DurationCount != callers || sharedDelta.Sketch.Count() != callers {
		t.Errorf("shared shard delta = (count=%d, durCount=%d, sketchCount=%d), want (%d, %d, %d)",
			sharedDelta.Count, sharedDelta.DurationCount, sharedDelta.Sketch.Count(), callers, callers, callers)
	}
}
