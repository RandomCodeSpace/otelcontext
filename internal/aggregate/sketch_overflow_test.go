package aggregate

import (
	"bytes"
	"context"
	"errors"
	"math"
	"path/filepath"
	"testing"
	"time"
)

// assertSketchEqual compares two sketches without relying on int32 loop
// bounds that wrap at math.MaxInt32.
func assertSketchEqual(t *testing.T, a, b *Sketch) {
	t.Helper()
	if a.count != b.count || a.zeroCount != b.zeroCount || a.binTotal != b.binTotal {
		t.Fatalf("totals differ: a=(count=%d zero=%d binTotal=%d) b=(count=%d zero=%d binTotal=%d)",
			a.count, a.zeroCount, a.binTotal, b.count, b.zeroCount, b.binTotal)
	}
	if a.collapsed != b.collapsed || a.scale != b.scale || a.hasBins != b.hasBins {
		t.Fatalf("metadata differs: a=(collapsed=%v scale=%d hasBins=%v) b=(collapsed=%v scale=%d hasBins=%v)",
			a.collapsed, a.scale, a.hasBins, b.collapsed, b.scale, b.hasBins)
	}
	if a.minIdx != b.minIdx || a.maxIdx != b.maxIdx {
		t.Fatalf("window differs: a=[%d,%d] b=[%d,%d]", a.minIdx, a.maxIdx, b.minIdx, b.maxIdx)
	}
	if a.bins != b.bins {
		t.Fatalf("bins differ for window [%d,%d]", a.minIdx, a.maxIdx)
	}
	if math.Float64bits(a.sum) != math.Float64bits(b.sum) {
		t.Fatalf("sum differs: a=%g b=%g", a.sum, b.sum)
	}
}

func TestSketchExtremeBucketMergeAndCodec(t *testing.T) {
	pairs := []struct {
		name string
		hi   int32
		lo   int32
	}{
		{name: "issue_2e9_pair", hi: 2_000_000_000, lo: -2_000_000_000},
		{name: "int32_extremes", hi: math.MaxInt32, lo: math.MinInt32},
		{name: "near_min_int32", hi: math.MinInt32 + 10, lo: math.MinInt32},
		{name: "near_max_int32", hi: math.MaxInt32, lo: math.MaxInt32 - 10},
	}

	for _, tc := range pairs {
		t.Run(tc.name, func(t *testing.T) {
			a := NewSketch()
			a.ObserveBucket(tc.hi, 3)

			b := NewSketch()
			b.ObserveBucket(tc.lo, 5)

			ab := *a
			ab.Merge(b)

			ba := *b
			ba.Merge(a)

			if ab.Count() != 8 || ba.Count() != 8 {
				t.Fatalf("merged counts = (%d, %d), want (8, 8)", ab.Count(), ba.Count())
			}
			assertSketchEqual(t, &ab, &ba)

			if ab.PopulatedBins() == 0 {
				t.Fatal("expected populated bins after merge")
			}

			enc := ab.Encode()
			dec, err := DecodeSketch(enc)
			if err != nil {
				t.Fatalf("DecodeSketch: %v", err)
			}
			assertSketchEqual(t, &ab, dec)
			if !bytes.Equal(enc, dec.Encode()) {
				t.Fatal("re-encoded bytes differ after round-trip")
			}

			for _, q := range []float64{0, 0.5, 0.99, 1} {
				v := ab.Quantile(q)
				if math.IsNaN(v) {
					t.Fatalf("Quantile(%g) returned NaN", q)
				}
			}

			ds := ab
			if err := ds.Downscale(0); err != nil {
				t.Fatalf("Downscale(0): %v", err)
			}
			if ds.Count() != 8 {
				t.Fatalf("downscaled count = %d, want 8", ds.Count())
			}
		})
	}
}

func TestSketchCollapseToBinCapAtMinInt32(t *testing.T) {
	s := NewSketch()
	for i := int32(0); i < SketchMaxSerializedBins+32; i++ {
		s.ObserveBucket(math.MinInt32+i, 1)
	}
	enc := s.Encode()
	dec, err := DecodeSketch(enc)
	if err != nil {
		t.Fatalf("DecodeSketch: %v", err)
	}
	if dec.Count() != s.Count() {
		t.Fatalf("decoded count = %d, want %d", dec.Count(), s.Count())
	}
	if dec.PopulatedBins() != SketchMaxSerializedBins {
		t.Fatalf("populated bins = %d, want %d", dec.PopulatedBins(), SketchMaxSerializedBins)
	}
	if !dec.Collapsed() {
		t.Fatal("expected collapsed flag after bin-cap collapse at MinInt32")
	}
}

func TestSketchCodecRejectsIndexPastMaxInt32(t *testing.T) {
	raw := sketchEncodeManual(0, 2, 1, math.MaxInt32, [][2]uint64{{0, 1}, {1, 1}})
	if _, err := DecodeSketch(raw); !errors.Is(err, ErrSketchCorrupt) {
		t.Fatalf("DecodeSketch(MaxInt32 + delta 1): got %v, want ErrSketchCorrupt", err)
	}
}

func TestExpHistogramRejectsOutOfSpanOffsetsAndCounts(t *testing.T) {
	clock := newClock(time.Unix(1_700_000_000, 0))
	eng := newTestEngine(t, clock, nil)
	r := eng.NewReducer(clock.Now())

	makePoint := func(offset int32) ExponentialHistogramInput {
		c := histCommon(1, 1)
		c.Timestamp = clock.Now()
		return ExponentialHistogramInput{
			HistogramCommon: c,
			Scale:           4,
			Positive:        ExpBuckets{Offset: offset, Counts: []uint64{1}},
		}
	}

	for _, tc := range []struct {
		name   string
		offset int32
	}{
		{name: "positive_2e9", offset: 2_000_000_000},
		{name: "negative_2e9", offset: -2_000_000_000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := makePoint(tc.offset)
			if _, err := FoldExponentialHistogram(in); !errors.Is(err, ErrHistogramMalformed) {
				t.Fatalf("FoldExponentialHistogram(offset=%d) err = %v, want ErrHistogramMalformed", tc.offset, err)
			}
			res := r.ReduceExponentialHistogramPoint(in)
			if !res.Rejected() || res.Outcome != MetricPointRejectedMalformed || res.Reason != ReasonMalformedPoint {
				t.Fatalf("reducer verdict = %+v, want rejected malformed_point", res)
			}
			if !errors.Is(res.Err, ErrHistogramMalformed) {
				t.Fatalf("reducer err = %v, want ErrHistogramMalformed", res.Err)
			}
		})
	}

	if got := r.Stats().Accepted[SignalMetric]; got != 0 {
		t.Fatalf("accepted metric points = %d, want 0", got)
	}
	if r.Len() != 0 {
		t.Fatalf("emitted deltas = %d, want 0", r.Len())
	}
}

func TestExpHistogramBucketIndexBoundsAllScales(t *testing.T) {
	// Verify positive scales 0..20 against sketchIndex of float64 extremes.
	for s := uint8(0); s <= SketchMaxScale; s++ {
		wantMin := sketchIndex(math.SmallestNonzeroFloat64, s)
		wantMax := sketchIndex(math.MaxFloat64, s)
		gotMin, gotMax := expBucketIndexRange(int32(s))
		if gotMin != int64(wantMin) || gotMax != int64(wantMax) {
			t.Fatalf("scale %d range = [%d,%d], want [%d,%d] from sketchIndex",
				s, gotMin, gotMax, wantMin, wantMax)
		}

		// Populated bucket at wantMin and wantMax must be accepted.
		for _, idx := range []int32{wantMin, wantMax} {
			in := ExponentialHistogramInput{
				HistogramCommon: histCommon(1, 1),
				Scale:           int32(s),
				Positive:        ExpBuckets{Offset: idx, Counts: []uint64{1}},
			}
			if _, err := FoldExponentialHistogram(in); err != nil {
				t.Fatalf("scale %d valid index %d rejected: %v", s, idx, err)
			}
		}

		// Populated bucket one past either bound must be refused on both sides.
		for _, idx := range []int32{wantMin - 1, wantMax + 1} {
			posIn := ExponentialHistogramInput{
				HistogramCommon: histCommon(1, 1),
				Scale:           int32(s),
				Positive:        ExpBuckets{Offset: idx, Counts: []uint64{1}},
			}
			if _, err := FoldExponentialHistogram(posIn); !errors.Is(err, ErrHistogramMalformed) {
				t.Fatalf("scale %d positive out-of-span index %d: got %v, want ErrHistogramMalformed", s, idx, err)
			}

			negIn := ExponentialHistogramInput{
				HistogramCommon: histCommon(1, -1),
				Scale:           int32(s),
				Negative:        ExpBuckets{Offset: idx, Counts: []uint64{1}},
			}
			if _, err := FoldExponentialHistogram(negIn); !errors.Is(err, ErrHistogramMalformed) {
				t.Fatalf("scale %d negative out-of-span index %d: got %v, want ErrHistogramMalformed", s, idx, err)
			}
		}
	}

	// Verify negative scales -10..-1 using arithmetic shift bounds.
	for s := ExpHistogramMinScale; s < 0; s++ {
		wantMin := int32(int64(-1075) >> (-s))
		wantMax := int32(int64(1023) >> (-s))

		for _, idx := range []int32{wantMin, wantMax} {
			in := ExponentialHistogramInput{
				HistogramCommon: histCommon(1, 1),
				Scale:           s,
				Positive:        ExpBuckets{Offset: idx, Counts: []uint64{1}},
			}
			if _, err := FoldExponentialHistogram(in); err != nil {
				t.Fatalf("scale %d valid index %d rejected: %v", s, idx, err)
			}
		}

		for _, idx := range []int32{wantMin - 1, wantMax + 1} {
			posIn := ExponentialHistogramInput{
				HistogramCommon: histCommon(1, 1),
				Scale:           s,
				Positive:        ExpBuckets{Offset: idx, Counts: []uint64{1}},
			}
			if _, err := FoldExponentialHistogram(posIn); !errors.Is(err, ErrHistogramMalformed) {
				t.Fatalf("scale %d positive out-of-span index %d: got %v, want ErrHistogramMalformed", s, idx, err)
			}
			negIn := ExponentialHistogramInput{
				HistogramCommon: histCommon(1, -1),
				Scale:           s,
				Negative:        ExpBuckets{Offset: idx, Counts: []uint64{1}},
			}
			if _, err := FoldExponentialHistogram(negIn); !errors.Is(err, ErrHistogramMalformed) {
				t.Fatalf("scale %d negative out-of-span index %d: got %v, want ErrHistogramMalformed", s, idx, err)
			}
		}
	}

	// Empty buckets outside the representable span are harmless.
	for _, tc := range []struct {
		name string
		in   ExponentialHistogramInput
	}{
		{
			name: "empty_positive_at_2e9",
			in: ExponentialHistogramInput{
				HistogramCommon: histCommon(2, 0),
				Scale:           4,
				ZeroCount:       2,
				Positive:        ExpBuckets{Offset: 2_000_000_000, Counts: []uint64{0, 0, 0}},
			},
		},
		{
			name: "empty_negative_at_minus_2e9",
			in: ExponentialHistogramInput{
				HistogramCommon: histCommon(2, 0),
				Scale:           4,
				ZeroCount:       2,
				Negative:        ExpBuckets{Offset: -2_000_000_000, Counts: []uint64{0, 0}},
			},
		},
		{
			name: "empty_padding_around_valid_bucket",
			in: ExponentialHistogramInput{
				HistogramCommon: histCommon(1, 1),
				Scale:           4,
				Positive:        ExpBuckets{Offset: -17186, Counts: []uint64{0, 1}},
			},
		},
		{
			name: "empty_past_max_int32",
			in: ExponentialHistogramInput{
				HistogramCommon: histCommon(1, 0),
				Scale:           4,
				ZeroCount:       1,
				Positive:        ExpBuckets{Offset: math.MaxInt32, Counts: []uint64{0, 0}},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := FoldExponentialHistogram(tc.in); err != nil {
				t.Fatalf("empty out-of-span buckets refused: %v", err)
			}
		})
	}
}

func TestRecoverSketchIndexExtremes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "aggregate.db")
	clock := newClock(time.Unix(3_000_000, 0).UTC())
	mutable := WindowStart(clock.Now())

	key1 := SeriesKey{TenantID: 1, ServiceID: 2, NameID: 10, Signal: SignalMetric}
	key2 := SeriesKey{TenantID: 1, ServiceID: 2, NameID: 11, Signal: SignalMetric}

	deltaWithBucket := func(idx int32, n uint64) *AggregateDelta {
		sk := NewSketch()
		sk.ObserveBucket(idx, n)
		return &AggregateDelta{
			Count:          1,
			HistogramCount: n,
			HistogramSum:   float64(n),
			Sketch:         sk,
		}
	}

	store := newTestStoreAt(t, path, StoreConfig{})
	if err := store.CommitGroup(&GroupBatch{
		Series: []SeriesRow{
			{ID: 1, Key: key1},
			{ID: 2, Key: key2},
		},
		Deltas: []DeltaRow{
			{SeriesID: 1, WindowStart: mutable, Delta: deltaWithBucket(2_000_000_000, 3)},
			{SeriesID: 2, WindowStart: mutable, Delta: deltaWithBucket(math.MaxInt32, 4)},
		},
	}); err != nil {
		t.Fatalf("CommitGroup 1: %v", err)
	}
	if err := store.CommitGroup(&GroupBatch{
		Deltas: []DeltaRow{
			{SeriesID: 1, WindowStart: mutable, Delta: deltaWithBucket(-2_000_000_000, 5)},
			{SeriesID: 2, WindowStart: mutable, Delta: deltaWithBucket(math.MinInt32, 6)},
		},
	}); err != nil {
		t.Fatalf("CommitGroup 2: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened := newTestStoreAt(t, path, StoreConfig{})
	eng := newTestEngine(t, clock, nil)
	stats, err := Recover(reopened, eng, nil, clock.Now(), RecoverOptions{})
	if err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if stats.ReplayedRows != 2 || stats.ReplayedSeries != 2 {
		t.Fatalf("recovery stats = %+v, want 2 replayed rows / 2 series", stats)
	}

	snap := eng.Snapshot()
	if count, _ := snap.Totals(SignalMetric); count != 4 {
		t.Fatalf("recovered metric point count = %d, want 4", count)
	}

	finStats, err := reopened.FinalizeWindow(mutable)
	if err != nil {
		t.Fatalf("FinalizeWindow: %v", err)
	}
	if finStats.Buckets != 2 {
		t.Fatalf("finalized buckets = %d, want 2", finStats.Buckets)
	}

	page, err := reopened.ReadBuckets(context.Background(), Selector{
		TenantID: 1,
		Start:    mutable,
		End:      mutable + 1,
	})
	if err != nil {
		t.Fatalf("ReadBuckets: %v", err)
	}
	if len(page.Buckets) != 2 {
		t.Fatalf("read %d finalized buckets, want 2", len(page.Buckets))
	}
	wantObs := map[SeriesID]uint64{1: 8, 2: 10}
	for _, b := range page.Buckets {
		if b.Delta.Count != 2 {
			t.Fatalf("series %d delta count = %d, want 2", b.SeriesID, b.Delta.Count)
		}
		if b.Delta.Sketch == nil || b.Delta.Sketch.Count() != wantObs[b.SeriesID] {
			t.Fatalf("series %d sketch count = %v, want %d", b.SeriesID, b.Delta.Sketch, wantObs[b.SeriesID])
		}
		if math.IsNaN(b.Delta.Sketch.Quantile(0.5)) {
			t.Fatalf("series %d Quantile(0.5) returned NaN", b.SeriesID)
		}
	}
}

func FuzzSketchAdd(f *testing.F) {
	f.Add(int32(2_000_000_000), uint8(1), uint8(4), int32(-2_000_000_000), uint8(1), uint8(4))
	f.Add(int32(math.MaxInt32), uint8(1), uint8(4), int32(math.MinInt32), uint8(1), uint8(4))
	f.Add(int32(math.MinInt32), uint8(16), uint8(0), int32(math.MaxInt32-15), uint8(16), uint8(20))
	f.Add(int32(0), uint8(8), uint8(4), int32(512), uint8(8), uint8(8))
	f.Add(int32(math.MinInt32+10), uint8(4), uint8(4), int32(math.MinInt32), uint8(4), uint8(4))

	f.Fuzz(func(t *testing.T, offA int32, lenA, scaleA uint8, offB int32, lenB, scaleB uint8) {
		scaleA %= SketchMaxScale + 1
		scaleB %= SketchMaxScale + 1
		nA := int(lenA%32) + 1
		nB := int(lenB%32) + 1

		a, err := NewSketchAtScale(scaleA)
		if err != nil {
			t.Fatalf("NewSketchAtScale(%d): %v", scaleA, err)
		}
		for i := 0; i < nA; i++ {
			idx := int64(offA) + int64(i)
			if idx > math.MaxInt32 {
				break
			}
			a.ObserveBucket(int32(idx), 1)
		}

		b, err := NewSketchAtScale(scaleB)
		if err != nil {
			t.Fatalf("NewSketchAtScale(%d): %v", scaleB, err)
		}
		for i := 0; i < nB; i++ {
			idx := int64(offB) + int64(i)
			if idx > math.MaxInt32 {
				break
			}
			b.ObserveBucket(int32(idx), 1)
		}

		ab := *a
		ab.Merge(b)

		ba := *b
		ba.Merge(a)

		if ab.Count() != a.Count()+b.Count() {
			t.Fatalf("ab count = %d, want %d", ab.Count(), a.Count()+b.Count())
		}
		if ba.Count() != ab.Count() {
			t.Fatalf("ba count = %d, want %d", ba.Count(), ab.Count())
		}
		if ab.binTotal != ba.binTotal || ab.collapsed != ba.collapsed || ab.scale != ba.scale {
			t.Fatalf("merge order mismatch: ab=(binTotal=%d collapsed=%v scale=%d) ba=(binTotal=%d collapsed=%v scale=%d)",
				ab.binTotal, ab.collapsed, ab.scale, ba.binTotal, ba.collapsed, ba.scale)
		}
		if ab.minIdx != ba.minIdx || ab.maxIdx != ba.maxIdx || ab.bins != ba.bins {
			t.Fatalf("merge order bins mismatch: ab=[%d,%d] ba=[%d,%d]", ab.minIdx, ab.maxIdx, ba.minIdx, ba.maxIdx)
		}

		enc := ab.Encode()
		dec, err := DecodeSketch(enc)
		if err != nil {
			t.Fatalf("DecodeSketch: %v", err)
		}
		if dec.Count() != ab.Count() {
			t.Fatalf("decoded count = %d, want %d", dec.Count(), ab.Count())
		}
		if math.IsNaN(ab.Quantile(0.5)) {
			t.Fatal("Quantile(0.5) returned NaN")
		}
	})
}

// Older binaries stored an infinite sum for extreme buckets. Recovery must
// read such a row, or the store can never start again.
func TestRecoverSketchWithInfiniteSum(t *testing.T) {
	clock := newClock(time.Unix(3_000_000, 0).UTC())
	window := WindowStart(clock.Now())
	store := newTestStore(t)
	key := SeriesKey{TenantID: 1, ServiceID: 2, NameID: 10, Signal: SignalMetric}
	oldRow := func(idx int32) *AggregateDelta {
		sk := NewSketch()
		sk.ObserveBucket(idx, 1)
		sk.sum = math.Inf(1)
		return &AggregateDelta{Count: 1, HistogramCount: 1, Sketch: sk}
	}
	for i, idx := range []int32{2_000_000_000, -2_000_000_000} {
		gb := &GroupBatch{Deltas: []DeltaRow{{SeriesID: 1, WindowStart: window, Delta: oldRow(idx)}}}
		if i == 0 {
			gb.Series = []SeriesRow{{ID: 1, Key: key}}
		}
		if err := store.CommitGroup(gb); err != nil {
			t.Fatalf("CommitGroup %d: %v", i, err)
		}
	}
	eng := newTestEngine(t, clock, nil)
	if _, err := Recover(store, eng, nil, clock.Now(), RecoverOptions{}); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	snap := eng.Snapshot()
	if got, _ := snap.Totals(SignalMetric); got != 2 {
		t.Fatalf("recovered points = %d, want 2", got)
	}
}

// A legal histogram with a very large bound must not store an unreadable sketch
// or publish an infinite quantile, which JSON cannot hold.
func TestLargeHistogramValuesStayFinite(t *testing.T) {
	explicit, err := FoldHistogram(HistogramInput{
		HistogramCommon: histCommon(100, 1),
		Bounds:          []float64{1e307, 1.7e308},
		BucketCounts:    []uint64{0, 100, 0},
	})
	if err != nil {
		t.Fatal(err)
	}
	top := NewSketch()
	top.Observe(math.MaxFloat64)
	top.Observe(math.MaxFloat64)
	for name, sk := range map[string]*Sketch{"explicit": explicit.Sketch, "top bucket": top} {
		dec, err := DecodeSketch(sk.Encode())
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if q := dec.Quantile(0.99); math.IsInf(q, 0) || q <= 0 {
			t.Errorf("%s: p99 = %g, want a finite value", name, q)
		}
	}
}
