package service

import (
	"context"
	"io"
	"math"
	"time"

	"github.com/cellargalaxy/geokeep/model"
	"github.com/cellargalaxy/geokeep/service/repo"
	"github.com/cellargalaxy/geokeep/tool"
	"github.com/pkg/errors"
	"github.com/sirupsen/logrus"
)

const exportFlushBatchSize = 200

func IngestPoints(ctx context.Context, inputs []model.PointInput) (model.PointBatchInsertResp, error) {
	var resp model.PointBatchInsertResp
	if len(inputs) == 0 {
		return resp, nil
	}
	if len(inputs) > repo.MaxBatchInsertSize {
		logrus.WithContext(ctx).WithFields(logrus.Fields{"count": len(inputs)}).Warn("写入位置点，超过单批上限")
		return resp, errors.Errorf("单批最多写入 %d 个位置点", repo.MaxBatchInsertSize)
	}

	points := make([]*model.Point, 0, len(inputs))
	var minNormalTs, maxNormalTs int64
	hasNormal := false
	var intrinsicAnomalies int64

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
			intrinsicAnomalies++
		} else {
			if !hasNormal {
				minNormalTs = point.Timestamp
				maxNormalTs = point.Timestamp
				hasNormal = true
			} else {
				if point.Timestamp < minNormalTs {
					minNormalTs = point.Timestamp
				}
				if point.Timestamp > maxNormalTs {
					maxNormalTs = point.Timestamp
				}
			}
		}
		points = append(points, point)
	}

	if len(points) == 0 {
		return resp, nil
	}

	inserted, err := repo.InsertPointsIgnoreDup(ctx, points)
	if err != nil {
		return resp, err
	}
	resp.Inserted = inserted
	resp.Skipped = int64(len(points)) - inserted
	resp.Anomalies = intrinsicAnomalies

	if inserted > 0 && hasNormal {
		window, err := repo.SelectNeighborNormalPoints(ctx, minNormalTs, maxNormalTs, tool.AnomalyContextPoints)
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

	logrus.WithContext(ctx).WithFields(logrus.Fields{
		"inserted":  resp.Inserted,
		"skipped":   resp.Skipped,
		"anomalies": resp.Anomalies,
	}).Info("写入位置点，完成")
	return resp, nil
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

func QueryMap(ctx context.Context, req model.PointMapReq) (any, error) {
	allPoints, err := repo.SelectPointsRange(ctx, req.StartTime, req.EndTime, req.IncludeAnomaly)
	if err != nil {
		return nil, err
	}

	normalPoints := make([]*model.Point, 0, len(allPoints))
	for _, point := range allPoints {
		if !point.Anomaly {
			normalPoints = append(normalPoints, point)
		}
	}

	normalSegments := tool.SegmentPoints(normalPoints, tool.DefaultTrackGapSeconds, tool.DefaultTrackGapMeters)
	stats := tool.CalcPointStats(allPoints, normalSegments)
	segments, simplifiedSeg := tool.BuildMapSegments(normalSegments, tool.MaxMapPolylineVertices)
	displayPoints, simplifiedPts := tool.DownsamplePoints(allPoints, tool.MaxMapMarkerPoints)
	stats.Simplified = simplifiedSeg || simplifiedPts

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
