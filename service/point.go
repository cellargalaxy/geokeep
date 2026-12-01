package service

import (
	"context"
	"io"
	"math"
	"sort"
	"time"

	"github.com/cellargalaxy/geokeep/model"
	"github.com/cellargalaxy/geokeep/service/repo"
	"github.com/cellargalaxy/geokeep/tool"
	"github.com/pkg/errors"
	"github.com/sirupsen/logrus"
)

const (
	exportFlushBatchSize     = 200
	anomalyClusterGapSeconds = 3600
)

func IngestPoints(ctx context.Context, inputs []model.PointInput) (model.PointBatchInsertResp, error) {
	var resp model.PointBatchInsertResp
	if len(inputs) == 0 {
		return resp, nil
	}
	if len(inputs) > repo.MaxBatchInsertSize {
		logrus.WithContext(ctx).WithFields(logrus.Fields{"count": len(inputs)}).Warn("写入位置点，超过单批上限")
		return resp, errors.Errorf("单批最多写入 %d 个位置点", repo.MaxBatchInsertSize)
	}

	normalPoints := make([]*model.Point, 0, len(inputs))
	intrinsicPoints := make([]*model.Point, 0)

	for _, input := range inputs {
		if input.Timestamp <= 0 {
			continue
		}
		if math.IsNaN(input.Latitude) || math.IsInf(input.Latitude, 0) ||
			math.IsNaN(input.Longitude) || math.IsInf(input.Longitude, 0) {
			continue
		}
		point := &model.Point{
			Timestamp: input.Timestamp,
			Latitude:  input.Latitude,
			Longitude: input.Longitude,
			Speed:     sanitizeNonNegative(input.Speed),
			Altitude:  sanitizeFinite(input.Altitude),
			Accuracy:  sanitizeNonNegative(input.Accuracy),
		}
		if tool.IsIntrinsicAnomaly(point) {
			point.Anomaly = true
			intrinsicPoints = append(intrinsicPoints, point)
		} else {
			normalPoints = append(normalPoints, point)
		}
	}

	totalValid := len(normalPoints) + len(intrinsicPoints)
	if totalValid == 0 {
		return resp, nil
	}

	var insertedNormal int64
	if len(normalPoints) > 0 {
		var err error
		insertedNormal, err = repo.InsertPointsIgnoreDup(ctx, normalPoints)
		if err != nil {
			return resp, err
		}
	}
	var insertedIntrinsic int64
	if len(intrinsicPoints) > 0 {
		var err error
		insertedIntrinsic, err = repo.InsertPointsIgnoreDup(ctx, intrinsicPoints)
		if err != nil {
			return resp, err
		}
	}

	resp.Inserted = insertedNormal + insertedIntrinsic
	resp.Skipped = int64(totalValid) - resp.Inserted
	// 仅统计实际新增写入的固有异常点，避免重复导入已有固有异常点时返回虚高异常数
	resp.Anomalies = insertedIntrinsic

	if insertedNormal > 0 {
		clusters := clusterNormalTimestamps(normalPoints, anomalyClusterGapSeconds)
		for _, cluster := range clusters {
			window, err := repo.SelectNeighborNormalPoints(ctx, cluster[0], cluster[1], tool.AnomalyContextPoints)
			if err != nil {
				return resp, err
			}
			anomalyIds := tool.DetectWindowAnomalies(window)
			if len(anomalyIds) > 0 {
				marked, err := repo.MarkPointsAnomaly(ctx, anomalyIds)
				if err != nil {
					return resp, err
				}
				resp.Anomalies += marked
			}
		}
	}

	logrus.WithContext(ctx).WithFields(logrus.Fields{
		"inserted":  resp.Inserted,
		"skipped":   resp.Skipped,
		"anomalies": resp.Anomalies,
	}).Info("写入位置点，完成")
	return resp, nil
}

// 按时间间隔将本批正常点拆分为若干局部时间簇，避免跨年或乱序批次拉取区间内全部无关历史记录
func clusterNormalTimestamps(points []*model.Point, gapSeconds int64) [][2]int64 {
	if len(points) == 0 {
		return nil
	}
	tsList := make([]int64, len(points))
	for i, point := range points {
		tsList[i] = point.Timestamp
	}
	sort.Slice(tsList, func(i, j int) bool { return tsList[i] < tsList[j] })

	clusters := make([][2]int64, 0, 4)
	startTs := tsList[0]
	prevTs := tsList[0]
	for i := 1; i < len(tsList); i++ {
		if tsList[i]-prevTs > gapSeconds {
			clusters = append(clusters, [2]int64{startTs, prevTs})
			startTs = tsList[i]
		}
		prevTs = tsList[i]
	}
	clusters = append(clusters, [2]int64{startTs, prevTs})
	return clusters
}

func SelectPoints(ctx context.Context, inquiry model.PointInquiry) (any, error) {
	if inquiry.Page <= 0 {
		inquiry.Page = 1
	}
	if inquiry.PageSize <= 0 {
		inquiry.PageSize = 50
	}
	if inquiry.PageSize > 500 {
		inquiry.PageSize = 500
	}
	list, total, err := repo.SelectPoints(ctx, inquiry)
	if err != nil {
		return nil, err
	}
	return model.PointSelectResp{List: list, Total: total}, nil
}

type streamingPointSampler struct {
	items      []*model.Point
	maxKeep    int
	stride     int
	seen       int
	simplified bool
	last       *model.Point
}

func newStreamingPointSampler(maxKeep int) *streamingPointSampler {
	return &streamingPointSampler{
		items:   make([]*model.Point, 0, 256),
		maxKeep: maxKeep,
		stride:  1,
	}
}

func (this *streamingPointSampler) add(point *model.Point) {
	copied := *point
	this.last = &copied
	if this.seen%this.stride == 0 {
		this.items = append(this.items, &copied)
		if len(this.items) > this.maxKeep*2 {
			compacted := make([]*model.Point, 0, this.maxKeep+1)
			for i := 0; i < len(this.items); i += 2 {
				compacted = append(compacted, this.items[i])
			}
			this.items = compacted
			this.stride *= 2
			this.simplified = true
		}
	}
	this.seen++
}

func (this *streamingPointSampler) finish() ([]*model.Point, bool) {
	if this.last != nil && len(this.items) > 0 && this.items[len(this.items)-1].Id != this.last.Id {
		this.items = append(this.items, this.last)
	}
	return this.items, this.simplified
}

type segmentAccumulator struct {
	segments       [][][2]float64
	vertexCount    int
	baseThreshold  int
	targetVertices int
	nextThreshold  int
	simplifyCalls  int
	simplified     bool
}

func newSegmentAccumulator(baseThreshold, targetVertices int) *segmentAccumulator {
	return &segmentAccumulator{
		segments:       make([][][2]float64, 0, 32),
		baseThreshold:  baseThreshold,
		targetVertices: targetVertices,
		nextThreshold:  baseThreshold,
	}
}

func (this *segmentAccumulator) add(seg [][2]float64) {
	if len(seg) < 2 {
		return
	}
	this.segments = append(this.segments, seg)
	this.vertexCount += len(seg)
	if this.vertexCount > this.nextThreshold {
		simplified, did := tool.SimplifyMapSegments(this.segments, this.targetVertices)
		this.segments = simplified
		this.vertexCount = 0
		for _, item := range this.segments {
			this.vertexCount += len(item)
		}
		this.simplifyCalls++
		if did {
			this.simplified = true
		}
		// 分段数量极大时压缩后顶点数仍可能超过固定阈值，按两倍上调下次触发阈值以维持线性均摊复杂度
		next := this.vertexCount * 2
		if next < this.baseThreshold {
			next = this.baseThreshold
		}
		this.nextThreshold = next
	}
}

func QueryMap(ctx context.Context, req model.PointMapReq) (any, error) {
	var stats model.PointStats
	var firstNormalTs, lastNormalTs int64
	var firstAnyTs, lastAnyTs int64
	hasNormal := false
	hasAny := false

	var lastNormal *model.Point
	var currentSeg [][2]float64
	segAcc := newSegmentAccumulator(tool.MaxMapPolylineVertices*8, tool.MaxMapPolylineVertices*2)

	normalSampler := newStreamingPointSampler(tool.MaxMapMarkerPoints)
	anomalySampler := newStreamingPointSampler(tool.MaxMapMarkerPoints / 3)

	flushSegment := func() {
		segAcc.add(currentSeg)
		currentSeg = nil
	}

	err := repo.StreamLightPoints(ctx, req.StartTime, req.EndTime, req.IncludeAnomaly, func(point *model.Point) error {
		stats.PointCount++
		if !hasAny {
			firstAnyTs = point.Timestamp
			lastAnyTs = point.Timestamp
			hasAny = true
		} else {
			if point.Timestamp < firstAnyTs {
				firstAnyTs = point.Timestamp
			}
			if point.Timestamp > lastAnyTs {
				lastAnyTs = point.Timestamp
			}
		}

		if point.Anomaly {
			stats.AnomalyCount++
			anomalySampler.add(point)
			return nil
		}

		stats.NormalCount++
		if !hasNormal {
			firstNormalTs = point.Timestamp
			lastNormalTs = point.Timestamp
			hasNormal = true
		} else {
			if point.Timestamp < firstNormalTs {
				firstNormalTs = point.Timestamp
			}
			if point.Timestamp > lastNormalTs {
				lastNormalTs = point.Timestamp
			}
		}
		normalSampler.add(point)

		coord := [2]float64{point.Longitude, point.Latitude}
		if lastNormal == nil {
			currentSeg = [][2]float64{coord}
		} else {
			dt := point.Timestamp - lastNormal.Timestamp
			dist := tool.HaversineMeters(lastNormal.Latitude, lastNormal.Longitude, point.Latitude, point.Longitude)
			if dt > tool.DefaultTrackGapSeconds || dist > tool.DefaultTrackGapMeters {
				flushSegment()
				currentSeg = [][2]float64{coord}
			} else {
				stats.DistanceMeters += dist
				currentSeg = append(currentSeg, coord)
			}
		}
		copied := *point
		lastNormal = &copied
		return nil
	})
	if err != nil {
		return nil, err
	}
	flushSegment()

	if hasNormal {
		stats.DurationSeconds = lastNormalTs - firstNormalTs
	} else if stats.PointCount > 1 {
		stats.DurationSeconds = lastAnyTs - firstAnyTs
	}

	segments, simplifiedSeg := tool.SimplifyMapSegments(segAcc.segments, tool.MaxMapPolylineVertices)
	sampledNormals, normCompacted := normalSampler.finish()
	sampledAnomalies, anomCompacted := anomalySampler.finish()
	displayPoints, simplifiedPts := tool.MergeDownsampledMapPoints(sampledNormals, sampledAnomalies, tool.MaxMapMarkerPoints)
	stats.Simplified = segAcc.simplified || simplifiedSeg || normCompacted || anomCompacted || simplifiedPts

	return model.PointMapResp{
		Points:   displayPoints,
		Segments: segments,
		Stats:    stats,
	}, nil
}

func QueryCalendar(ctx context.Context, req model.PointCalendarReq) (any, error) {
	if req.Year < 1970 || req.Year > 2200 || req.Month < 1 || req.Month > 12 {
		logrus.WithContext(ctx).WithFields(logrus.Fields{"year": req.Year, "month": req.Month}).Warn("查询日历有记录日期，年月非法")
		return nil, errors.Errorf("查询日历有记录日期，年月非法")
	}
	loc := time.FixedZone("client", req.TzOffsetMin*60)
	start := time.Date(req.Year, time.Month(req.Month), 1, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 1, 0).Add(-time.Second)

	dates, err := repo.SelectActiveDates(ctx, start.Unix(), end.Unix(), req.TzOffsetMin, req.IncludeAnomaly)
	if err != nil {
		return nil, err
	}
	return model.PointCalendarResp{Dates: dates}, nil
}

func DeletePoints(ctx context.Context, req model.PointDeleteReq) (any, error) {
	deleted, err := repo.DeletePointsByIds(ctx, req.Ids)
	if err != nil {
		return nil, err
	}
	logrus.WithContext(ctx).WithFields(logrus.Fields{"deleted": deleted}).Info("删除位置点，完成")
	return model.PointDeleteResp{Deleted: deleted}, nil
}

func ValidateExportParams(ctx context.Context, startTime, endTime int64, format string) error {
	if format != model.ExportFormatGpx && format != model.ExportFormatGeojson {
		logrus.WithContext(ctx).WithFields(logrus.Fields{"format": format}).Warn("导出位置点，格式不支持")
		return errors.Errorf("不支持的导出格式: %s", format)
	}
	return repo.CheckUnixRange(ctx, startTime, endTime)
}

func StreamExportPoints(ctx context.Context, startTime, endTime int64, includeAnomaly bool, format string, writer io.Writer, flush func()) error {
	type pointStreamWriter interface {
		WriteHeader() error
		WritePoint(point *model.Point) error
		WriteFooter() error
	}

	var streamWriter pointStreamWriter
	switch format {
	case model.ExportFormatGpx:
		streamWriter = tool.NewGpxStreamWriter(writer)
	case model.ExportFormatGeojson:
		streamWriter = tool.NewGeojsonStreamWriter(writer)
	default:
		logrus.WithContext(ctx).WithFields(logrus.Fields{"format": format}).Warn("导出位置点，格式不支持")
		return errors.Errorf("导出位置点，格式不支持: %s", format)
	}

	if err := streamWriter.WriteHeader(); err != nil {
		return errors.Errorf("导出位置点，写文件头异常: %+v", err)
	}
	if flush != nil {
		flush()
	}

	count := 0
	err := repo.StreamPoints(ctx, startTime, endTime, includeAnomaly, func(point *model.Point) error {
		if err := streamWriter.WritePoint(point); err != nil {
			return errors.Errorf("导出位置点，写数据流异常: %+v", err)
		}
		count++
		if flush != nil && count%exportFlushBatchSize == 0 {
			flush()
		}
		return nil
	})
	if err != nil {
		return err
	}

	if err := streamWriter.WriteFooter(); err != nil {
		return errors.Errorf("导出位置点，写文件尾异常: %+v", err)
	}
	if flush != nil {
		flush()
	}
	logrus.WithContext(ctx).WithFields(logrus.Fields{"format": format, "count": count}).Info("导出位置点，完成")
	return nil
}

func sanitizeNonNegative(val *float64) *float64 {
	if val == nil || math.IsNaN(*val) || math.IsInf(*val, 0) || *val < 0 {
		return nil
	}
	copied := *val
	return &copied
}

func sanitizeFinite(val *float64) *float64 {
	if val == nil || math.IsNaN(*val) || math.IsInf(*val, 0) {
		return nil
	}
	copied := *val
	return &copied
}
