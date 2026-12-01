package service

import (
	"context"
	"errors"
	"math"
	"path/filepath"
	"testing"

	"github.com/cellargalaxy/geokeep/model"
	"github.com/cellargalaxy/geokeep/rdb"
	"github.com/cellargalaxy/geokeep/tool"
)

func TestQueryMapLargeStreamSimplificationAndExactStats(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "service_map_test.db")
	if err := rdb.InitWithPath(ctx, dbPath); err != nil {
		t.Fatalf("rdb.InitWithPath failed: %+v", err)
	}
	t.Cleanup(func() {
		_ = rdb.Close(ctx)
	})

	const (
		seg1Count    = 16000
		seg2Count    = 16000
		anomalyCount = 20
		baseTs       = int64(1700000000)
	)
	totalNormal := seg1Count + seg2Count
	points := make([]*model.Point, 0, totalNormal+anomalyCount)

	var expectedDist float64
	var prevLat, prevLon float64

	// 第一段：13000 个带微小折线起伏的正常点（确保总顶点数超过 25000 触发抽稀）
	for i := 0; i < seg1Count; i++ {
		lat := 31.20 + float64(i)*0.0001
		lon := 121.40 + math.Sin(float64(i)*0.15)*0.001
		ts := baseTs + int64(i*5)
		if i > 0 {
			expectedDist += tool.HaversineMeters(prevLat, prevLon, lat, lon)
		}
		prevLat, prevLon = lat, lon
		points = append(points, &model.Point{
			Timestamp: ts,
			Latitude:  lat,
			Longitude: lon,
		})
	}

	// 第二段：与第一段间隔超过 1800 秒形成独立轨迹段
	seg2BaseTs := baseTs + int64(seg1Count*5) + 3600
	for i := 0; i < seg2Count; i++ {
		lat := 32.50 + float64(i)*0.0001
		lon := 121.60 + math.Cos(float64(i)*0.15)*0.001
		ts := seg2BaseTs + int64(i*5)
		if i > 0 {
			expectedDist += tool.HaversineMeters(prevLat, prevLon, lat, lon)
		}
		prevLat, prevLon = lat, lon
		points = append(points, &model.Point{
			Timestamp: ts,
			Latitude:  lat,
			Longitude: lon,
		})
	}
	lastNormalTs := seg2BaseTs + int64((seg2Count-1)*5)

	// 插入稀疏异常噪点（不计入正常里程，但应被保留在抽稀后的展示点中）
	for i := 0; i < anomalyCount; i++ {
		points = append(points, &model.Point{
			Timestamp: baseTs + int64(i*1000+3),
			Latitude:  0,
			Longitude: 0,
			Anomaly:   true,
		})
	}

	inserted, err := rdb.InsertPointsIgnoreDup(ctx, points)
	if err != nil || inserted != int64(len(points)) {
		t.Fatalf("InsertPointsIgnoreDup failed: inserted=%d want=%d err=%+v", inserted, len(points), err)
	}

	rawResp, err := QueryMap(ctx, model.PointMapReq{
		StartTime:      baseTs,
		EndTime:        lastNormalTs + 100,
		IncludeAnomaly: true,
	})
	if err != nil {
		t.Fatalf("QueryMap failed: %+v", err)
	}
	resp, ok := rawResp.(model.PointMapResp)
	if !ok {
		t.Fatalf("unexpected response type: %T", rawResp)
	}

	if !resp.Stats.Simplified {
		t.Fatalf("expected stats.Simplified=true for %d points", len(points))
	}
	if resp.Stats.PointCount != int64(totalNormal+anomalyCount) {
		t.Fatalf("PointCount mismatch: got=%d want=%d", resp.Stats.PointCount, totalNormal+anomalyCount)
	}
	if resp.Stats.NormalCount != int64(totalNormal) || resp.Stats.AnomalyCount != anomalyCount {
		t.Fatalf("Normal/Anomaly count mismatch: got=(%d,%d) want=(%d,%d)",
			resp.Stats.NormalCount, resp.Stats.AnomalyCount, totalNormal, anomalyCount)
	}
	if resp.Stats.DurationSeconds != lastNormalTs-baseTs {
		t.Fatalf("DurationSeconds mismatch: got=%d want=%d", resp.Stats.DurationSeconds, lastNormalTs-baseTs)
	}
	if math.Abs(resp.Stats.DistanceMeters-expectedDist) > 1e-3 {
		t.Fatalf("DistanceMeters mismatch (must be unsimplified): got=%.4f want=%.4f", resp.Stats.DistanceMeters, expectedDist)
	}
	if len(resp.Points) > tool.MaxMapMarkerPoints {
		t.Fatalf("display points exceeded limit: got=%d max=%d", len(resp.Points), tool.MaxMapMarkerPoints)
	}
	if len(resp.Segments) != 2 {
		t.Fatalf("expected 2 track segments, got=%d", len(resp.Segments))
	}
	totalVertices := 0
	for _, seg := range resp.Segments {
		totalVertices += len(seg)
	}
	if totalVertices > tool.MaxMapPolylineVertices {
		t.Fatalf("simplified vertices exceeded limit: got=%d max=%d", totalVertices, tool.MaxMapPolylineVertices)
	}

	keptAnomalies := 0
	for i, pt := range resp.Points {
		if pt.Anomaly {
			keptAnomalies++
		}
		if i > 0 && pt.Timestamp < resp.Points[i-1].Timestamp {
			t.Fatalf("returned points out of chronological order at index %d", i)
		}
	}
	if keptAnomalies != anomalyCount {
		t.Fatalf("expected all %d sparse anomalies preserved, got=%d", anomalyCount, keptAnomalies)
	}
}

func TestStreamingPointSamplerCompactionAndTailPreservation(t *testing.T) {
	sampler := newStreamingPointSampler(4)
	for i := 1; i <= 35; i++ {
		sampler.add(&model.Point{
			Id:        int64(i),
			Timestamp: 1700000000 + int64(i*10),
			Latitude:  31.2 + float64(i)*0.0001,
			Longitude: 121.4,
		})
	}
	items, simplified := sampler.finish()
	if !simplified {
		t.Fatalf("expected streamingPointSampler simplified=true")
	}
	if sampler.stride <= 1 {
		t.Fatalf("expected stride > 1 after compaction, got=%d", sampler.stride)
	}
	if len(items) == 0 || items[0].Id != 1 || items[len(items)-1].Id != 35 {
		t.Fatalf("expected first id 1 and tail id 35 preserved, got len=%d", len(items))
	}
	for i := 1; i < len(items); i++ {
		if items[i].Id <= items[i-1].Id {
			t.Fatalf("sampled ids not strictly increasing at %d: %d <= %d", i, items[i].Id, items[i-1].Id)
		}
	}
}

func TestSegmentAccumulatorDynamicThresholdPreventsQuadraticSimplification(t *testing.T) {
	acc := newSegmentAccumulator(16, 4)
	for i := 0; i < 1000; i++ {
		baseLon := 121.0 + float64(i)*0.01
		acc.add([][2]float64{
			{baseLon, 31.0},
			{baseLon + 0.001, 31.001},
		})
	}
	if len(acc.segments) != 1000 {
		t.Fatalf("expected 1000 segments retained, got=%d", len(acc.segments))
	}
	if !acc.simplified {
		t.Fatalf("expected incremental simplification triggered")
	}
	// 动态倍增阈值应将 1000 个超限分段的抽稀触发次数控制在对数级（约 8 次），而非平方级的近千次
	if acc.simplifyCalls > 12 {
		t.Fatalf("expected logarithmic simplifyCalls <= 12, got=%d", acc.simplifyCalls)
	}
	if acc.nextThreshold < acc.vertexCount {
		t.Fatalf("expected nextThreshold >= vertexCount, got next=%d vertices=%d", acc.nextThreshold, acc.vertexCount)
	}
}

func TestBackupFailurePreservesExistingBackups(t *testing.T) {
	ctx := context.Background()
	backupErr := errors.New("disk full")

	clearCalled := false
	err := backupAndClear(
		ctx,
		func(context.Context) error { return backupErr },
		func(context.Context) error {
			clearCalled = true
			return nil
		},
	)
	if !errors.Is(err, backupErr) {
		t.Fatalf("expected backup error propagated, got=%v", err)
	}
	if clearCalled {
		t.Fatalf("ClearBackup must not be called when Backup fails")
	}

	clearCalled = false
	err = backupAndClear(
		ctx,
		func(context.Context) error { return nil },
		func(context.Context) error {
			clearCalled = true
			return nil
		},
	)
	if err != nil {
		t.Fatalf("expected nil error when backup and clear succeed, got=%v", err)
	}
	if !clearCalled {
		t.Fatalf("expected ClearBackup called after Backup succeeds")
	}
}
