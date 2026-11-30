package repo

import (
	"context"

	"github.com/cellargalaxy/geokeep/model"
	"github.com/cellargalaxy/geokeep/rdb"
	"github.com/pkg/errors"
	"github.com/sirupsen/logrus"
)

const (
	MaxBatchInsertSize = 10000
	MaxBatchDeleteSize = 5000
)

var validPointSorts = map[string]bool{
	"":                      true,
	model.SortTimestampAsc:  true,
	model.SortTimestampDesc: true,
}

func InsertPointsIgnoreDup(ctx context.Context, points []*model.Point) (int64, error) {
	if len(points) == 0 {
		return 0, nil
	}
	if len(points) > MaxBatchInsertSize {
		logrus.WithContext(ctx).WithFields(logrus.Fields{"count": len(points)}).Warn("批量写入位置点，超过单批上限")
		return 0, errors.Errorf("批量写入位置点，超过单批上限: %d", len(points))
	}
	return rdb.InsertPointsIgnoreDup(ctx, points)
}

func SelectPoints(ctx context.Context, inquiry model.PointInquiry) ([]*model.Point, int64, error) {
	if err := checkUnixRange(ctx, inquiry.StartTime, inquiry.EndTime); err != nil {
		return nil, 0, err
	}
	if !validPointSorts[inquiry.Sort] {
		logrus.WithContext(ctx).WithFields(logrus.Fields{"sort": inquiry.Sort}).Warn("查询位置点，排序非法")
		return nil, 0, errors.Errorf("查询位置点，排序非法: %s", inquiry.Sort)
	}
	if inquiry.Sort == "" {
		inquiry.Sort = model.SortTimestampDesc
	}
	return rdb.SelectPoints(ctx, inquiry)
}

func SelectPointsRange(ctx context.Context, startTime, endTime int64, includeAnomaly bool) ([]*model.Point, error) {
	if err := checkUnixRange(ctx, startTime, endTime); err != nil {
		return nil, err
	}
	return rdb.SelectPointsRange(ctx, startTime, endTime, includeAnomaly)
}

func SelectNeighborNormalPoints(ctx context.Context, minTs, maxTs int64, contextCount int) ([]*model.Point, error) {
	if err := checkUnixRange(ctx, minTs, maxTs); err != nil {
		return nil, err
	}
	return rdb.SelectNeighborNormalPoints(ctx, minTs, maxTs, contextCount)
}

func MarkPointsAnomaly(ctx context.Context, ids []int64) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	return rdb.MarkPointsAnomaly(ctx, ids)
}

func DeletePointsByIds(ctx context.Context, ids []int64) (int64, error) {
	if len(ids) == 0 {
		logrus.WithContext(ctx).WithFields(logrus.Fields{}).Warn("删除位置点，编号列表为空")
		return 0, errors.Errorf("删除位置点，编号列表为空")
	}
	if len(ids) > MaxBatchDeleteSize {
		logrus.WithContext(ctx).WithFields(logrus.Fields{"count": len(ids)}).Warn("删除位置点，超过单次上限")
		return 0, errors.Errorf("删除位置点，超过单次上限: %d", len(ids))
	}
	return rdb.DeletePointsByIds(ctx, ids)
}

func SelectActiveDates(ctx context.Context, startTime, endTime int64, tzOffsetMin int, includeAnomaly bool) ([]string, error) {
	if err := checkUnixRange(ctx, startTime, endTime); err != nil {
		return nil, err
	}
	if tzOffsetMin < -14*60 || tzOffsetMin > 14*60 {
		logrus.WithContext(ctx).WithFields(logrus.Fields{"tzOffsetMin": tzOffsetMin}).Warn("查询日历有记录日期，时区偏移非法")
		return nil, errors.Errorf("查询日历有记录日期，时区偏移非法: %d", tzOffsetMin)
	}
	return rdb.SelectActiveDates(ctx, startTime, endTime, tzOffsetMin, includeAnomaly)
}

func StreamPoints(ctx context.Context, startTime, endTime int64, includeAnomaly bool, handle func(point *model.Point) error) error {
	if err := CheckUnixRange(ctx, startTime, endTime); err != nil {
		return err
	}
	return rdb.StreamPoints(ctx, startTime, endTime, includeAnomaly, handle)
}

func StreamLightPoints(ctx context.Context, startTime, endTime int64, includeAnomaly bool, handle func(point *model.Point) error) error {
	if err := CheckUnixRange(ctx, startTime, endTime); err != nil {
		return err
	}
	return rdb.StreamLightPoints(ctx, startTime, endTime, includeAnomaly, handle)
}

func CheckUnixRange(ctx context.Context, startTime, endTime int64) error {
	if startTime < 0 || endTime < 0 {
		logrus.WithContext(ctx).WithFields(logrus.Fields{"startTime": startTime, "endTime": endTime}).Warn("校验时间范围，时间戳不能为负")
		return errors.Errorf("校验时间范围，时间戳不能为负")
	}
	if startTime > 0 && endTime > 0 && startTime > endTime {
		logrus.WithContext(ctx).WithFields(logrus.Fields{"startTime": startTime, "endTime": endTime}).Warn("校验时间范围，开始时间晚于结束时间")
		return errors.Errorf("校验时间范围，开始时间晚于结束时间")
	}
	return nil
}

func checkUnixRange(ctx context.Context, startTime, endTime int64) error {
	return CheckUnixRange(ctx, startTime, endTime)
}
