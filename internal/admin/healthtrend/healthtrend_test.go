package healthtrend

import "testing"

func TestBuildPointsAggregatesFiveMinuteBuckets(t *testing.T) {
	now := int64(1700001800)
	bucket := BucketStart(now)
	points := BuildPoints(now, []Aggregate{
		{
			BucketStart:    bucket,
			SuccessCount:   2,
			FailureCount:   1,
			LatencyTotal:   450,
			LatencyCount:   3,
			LastObservedAt: bucket + 42,
		},
	})
	if len(points) != BucketCount {
		t.Fatalf("points len=%d, want %d", len(points), BucketCount)
	}
	latest := points[len(points)-1]
	if latest.BucketStart != bucket {
		t.Fatalf("latest bucket start=%d, want %d", latest.BucketStart, bucket)
	}
	if latest.State != StateWarning {
		t.Fatalf("latest state=%q, want %q", latest.State, StateWarning)
	}
	if latest.SuccessCount != 2 || latest.FailureCount != 1 || latest.TotalCount != 3 {
		t.Fatalf("latest counts=%d/%d/%d, want 2/1/3", latest.SuccessCount, latest.FailureCount, latest.TotalCount)
	}
	if latest.AvgLatencyMs != 150 {
		t.Fatalf("latest avg latency=%d, want 150", latest.AvgLatencyMs)
	}
	if latest.PassRate < 0.6666 || latest.PassRate > 0.6667 {
		t.Fatalf("latest pass rate=%f, want about 0.6667", latest.PassRate)
	}
	if latest.LastObservedAt != bucket+42 {
		t.Fatalf("latest observed at=%d, want %d", latest.LastObservedAt, bucket+42)
	}
	if points[0].State != StateUnknown || points[0].TotalCount != 0 {
		t.Fatalf("first point=%+v, want empty unknown bucket", points[0])
	}
}

func TestSummarizePointsUsesObservedBuckets(t *testing.T) {
	now := int64(1700001800)
	points := BuildPoints(now, []Aggregate{
		{BucketStart: BucketStart(now) - BucketIntervalSeconds, SuccessCount: 1, LatencyTotal: 100, LatencyCount: 1, LastObservedAt: BucketStart(now) - BucketIntervalSeconds + 20},
		{BucketStart: BucketStart(now), FailureCount: 2, LastObservedAt: BucketStart(now) + 30},
	})
	summary := Summarize(points)
	if summary.SuccessCount != 1 || summary.FailureCount != 2 || summary.TotalCount != 3 {
		t.Fatalf("summary counts=%d/%d/%d, want 1/2/3", summary.SuccessCount, summary.FailureCount, summary.TotalCount)
	}
	if summary.ObservedBucketCount != 2 {
		t.Fatalf("observed buckets=%d, want 2", summary.ObservedBucketCount)
	}
	if summary.AvgLatencyMs != 100 {
		t.Fatalf("summary avg latency=%d, want 100", summary.AvgLatencyMs)
	}
	if summary.LastObservedAt != BucketStart(now)+30 {
		t.Fatalf("last observed=%d, want precise latest observation", summary.LastObservedAt)
	}
}

func TestSummarizePointsWeightsLatencyBySampleCount(t *testing.T) {
	now := int64(1700001800)
	bucket := BucketStart(now)
	points := BuildPoints(now, []Aggregate{
		{BucketStart: bucket - BucketIntervalSeconds, SuccessCount: 1, LatencyTotal: 100, LatencyCount: 1},
		{BucketStart: bucket, SuccessCount: 10, LatencyTotal: 5000, LatencyCount: 10},
	})
	summary := Summarize(points)
	if summary.AvgLatencyMs != 463 {
		t.Fatalf("weighted avg latency=%d, want 463", summary.AvgLatencyMs)
	}
}

func TestBuildPointsPreservesProbeSourceAlongsideTraffic(t *testing.T) {
	points := BuildPointsForWindow(1800000000, 1800003599, 3600, []Aggregate{
		{BucketStart: 1800000000, SuccessCount: 1, ProbeCount: 1, ProbeFailure: 1, Source: "mixed", LastObservedAt: 1800000010},
		{BucketStart: 1800000300, FailureCount: 1, ProbeCount: 1, ProbeFailure: 1, Source: "probe", LastObservedAt: 1800000310},
		{BucketStart: 1800000600, ProbeCount: 1, ProbeMissed: 1, Source: "probe", LastObservedAt: 1800000610},
	})
	if len(points) != 1 {
		t.Fatalf("point count = %d, want 1", len(points))
	}
	point := points[0]
	if point.Source != "mixed" || point.SuccessCount != 1 || point.FailureCount != 1 || point.TotalCount != 2 {
		t.Fatalf("point = %+v, want traffic and probe observations in separate five-minute buckets", point)
	}
	if point.ProbeCount != 3 || point.ProbeFailureCount != 2 || point.ProbeMissedCount != 1 || point.State != StateWarning {
		t.Fatalf("probe fields/state = %+v, want two failed probes, one missed probe and warning summary", point)
	}
}
