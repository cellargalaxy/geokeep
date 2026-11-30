package rdb

import (
	"context"

	"github.com/cellargalaxy/geokeep/model"
	"github.com/pkg/errors"
	"github.com/sirupsen/logrus"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	insertChunkSize = 500
	streamBatchSize = 1000
)

var pointSortMap = map[string]string{
	model.SortTimestampAsc:  "timestamp asc, id asc",
	model.SortTimestampDesc: "timestamp desc, id desc",
}

func InsertPointsIgnoreDup(ctx context.Context, points []*model.Point) (int64, error) {
	db, err := GetDb(ctx)
	if err != nil {
		return 0, err
	}
	return insertPointsIgnoreDup(ctx, db, points)
}
func insertPointsIgnoreDup(ctx context.Context, db *gorm.DB, points []*model.Point) (int64, error) {
	if len(points) == 0 {
		return 0, nil
	}
	var inserted int64
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for start := 0; start < len(points); start += insertChunkSize {
			end := start + insertChunkSize
			if end > len(points) {
				end = len(points)
			}
			chunk := points[start:end]
			result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&chunk)
			if result.Error != nil {
				logrus.WithContext(ctx).WithFields(logrus.Fields{"err": result.Error}).Error("写入位置点，异常")
				return errors.Errorf("写入位置点，异常: %+v", result.Error)
			}
			inserted += result.RowsAffected
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return inserted, nil
}

func SelectPoints(ctx context.Context, inquiry model.PointInquiry) ([]*model.Point, int64, error) {
	db, err := GetDb(ctx)
	if err != nil {
		return nil, 0, err
	}
	return selectPoints(ctx, db, inquiry)
}
func selectPoints(ctx context.Context, db *gorm.DB, inquiry model.PointInquiry) ([]*model.Point, int64, error) {
	tx := applyPointTimeFilter(db.WithContext(ctx).Model(&model.Point{}), inquiry.StartTime, inquiry.EndTime, inquiry.IncludeAnomaly)

	var total int64
	if err := tx.Count(&total).Error; err != nil {
		logrus.WithContext(ctx).WithFields(logrus.Fields{"err": err}).Error("查询位置点总数，异常")
		return nil, 0, errors.Errorf("查询位置点总数，异常: %+v", err)
	}
	if total == 0 {
		return []*model.Point{}, 0, nil
	}

	tx, err := sortOrder(ctx, tx, pointSortMap, inquiry.Sort, model.SortTimestampDesc)
	if err != nil {
		return nil, 0, err
	}
	tx, err = pageLimit(ctx, tx, inquiry.Page, inquiry.PageSize)
	if err != nil {
		return nil, 0, err
	}

	var list []*model.Point
	if err := tx.Find(&list).Error; err != nil {
		logrus.WithContext(ctx).WithFields(logrus.Fields{"err": err}).Error("查询位置点列表，异常")
		return nil, 0, errors.Errorf("查询位置点列表，异常: %+v", err)
	}
	return list, total, nil
}

func SelectPointsRange(ctx context.Context, startTime, endTime int64, includeAnomaly bool) ([]*model.Point, error) {
	db, err := GetDb(ctx)
	if err != nil {
		return nil, err
	}
	return selectPointsRange(ctx, db, startTime, endTime, includeAnomaly)
}
func selectPointsRange(ctx context.Context, db *gorm.DB, startTime, endTime int64, includeAnomaly bool) ([]*model.Point, error) {
	tx := applyPointTimeFilter(db.WithContext(ctx).Model(&model.Point{}), startTime, endTime, includeAnomaly)
	var list []*model.Point
	if err := tx.Order("timestamp asc, id asc").Find(&list).Error; err != nil {
		logrus.WithContext(ctx).WithFields(logrus.Fields{"err": err}).Error("查询时段位置点，异常")
		return nil, errors.Errorf("查询时段位置点，异常: %+v", err)
	}
	return list, nil
}

func SelectNeighborNormalPoints(ctx context.Context, minTs, maxTs int64, contextCount int) ([]*model.Point, error) {
	db, err := GetDb(ctx)
	if err != nil {
		return nil, err
	}
	return selectNeighborNormalPoints(ctx, db, minTs, maxTs, contextCount)
}
func selectNeighborNormalPoints(ctx context.Context, db *gorm.DB, minTs, maxTs int64, contextCount int) ([]*model.Point, error) {
	if contextCount <= 0 {
		contextCount = 6
	}
	var before []*model.Point
	if err := db.WithContext(ctx).Model(&model.Point{}).
		Where("anomaly = ? AND timestamp < ?", false, minTs).
		Order("timestamp desc, id desc").
		Limit(contextCount).
		Find(&before).Error; err != nil {
		logrus.WithContext(ctx).WithFields(logrus.Fields{"err": err}).Error("查询前序正常点，异常")
		return nil, errors.Errorf("查询前序正常点，异常: %+v", err)
	}
	for left, right := 0, len(before)-1; left < right; left, right = left+1, right-1 {
		before[left], before[right] = before[right], before[left]
	}

	var middle []*model.Point
	if err := db.WithContext(ctx).Model(&model.Point{}).
		Where("anomaly = ? AND timestamp >= ? AND timestamp <= ?", false, minTs, maxTs).
		Order("timestamp asc, id asc").
		Find(&middle).Error; err != nil {
		logrus.WithContext(ctx).WithFields(logrus.Fields{"err": err}).Error("查询窗口正常点，异常")
		return nil, errors.Errorf("查询窗口正常点，异常: %+v", err)
	}

	var after []*model.Point
	if err := db.WithContext(ctx).Model(&model.Point{}).
		Where("anomaly = ? AND timestamp > ?", false, maxTs).
		Order("timestamp asc, id asc").
		Limit(contextCount).
		Find(&after).Error; err != nil {
		logrus.WithContext(ctx).WithFields(logrus.Fields{"err": err}).Error("查询后续正常点，异常")
		return nil, errors.Errorf("查询后续正常点，异常: %+v", err)
	}

	combined := make([]*model.Point, 0, len(before)+len(middle)+len(after))
	combined = append(combined, before...)
	combined = append(combined, middle...)
	combined = append(combined, after...)
	return combined, nil
}

func MarkPointsAnomaly(ctx context.Context, ids []int64) (int64, error) {
	db, err := GetDb(ctx)
	if err != nil {
		return 0, err
	}
	return markPointsAnomaly(ctx, db, ids)
}
func markPointsAnomaly(ctx context.Context, db *gorm.DB, ids []int64) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	var updated int64
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for start := 0; start < len(ids); start += insertChunkSize {
			end := start + insertChunkSize
			if end > len(ids) {
				end = len(ids)
			}
			result := tx.Model(&model.Point{}).Where("id IN (?) AND anomaly = ?", ids[start:end], false).Update("anomaly", true)
			if result.Error != nil {
				logrus.WithContext(ctx).WithFields(logrus.Fields{"err": result.Error}).Error("标记异常点，异常")
				return errors.Errorf("标记异常点，异常: %+v", result.Error)
			}
			updated += result.RowsAffected
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return updated, nil
}

func DeletePointsByIds(ctx context.Context, ids []int64) (int64, error) {
	db, err := GetDb(ctx)
	if err != nil {
		return 0, err
	}
	return deletePointsByIds(ctx, db, ids)
}
func deletePointsByIds(ctx context.Context, db *gorm.DB, ids []int64) (int64, error) {
	if len(ids) == 0 {
		logrus.WithContext(ctx).WithFields(logrus.Fields{}).Error("删除位置点，编号列表为空")
		return 0, errors.Errorf("删除位置点，编号列表为空")
	}
	var deleted int64
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for start := 0; start < len(ids); start += insertChunkSize {
			end := start + insertChunkSize
			if end > len(ids) {
				end = len(ids)
			}
			result := tx.Where("id IN (?)", ids[start:end]).Delete(&model.Point{})
			if result.Error != nil {
				logrus.WithContext(ctx).WithFields(logrus.Fields{"err": result.Error}).Error("删除位置点，异常")
				return errors.Errorf("删除位置点，异常: %+v", result.Error)
			}
			deleted += result.RowsAffected
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return deleted, nil
}

func SelectActiveDates(ctx context.Context, startTime, endTime int64, tzOffsetMin int, includeAnomaly bool) ([]string, error) {
	db, err := GetDb(ctx)
	if err != nil {
		return nil, err
	}
	return selectActiveDates(ctx, db, startTime, endTime, tzOffsetMin, includeAnomaly)
}
func selectActiveDates(ctx context.Context, db *gorm.DB, startTime, endTime int64, tzOffsetMin int, includeAnomaly bool) ([]string, error) {
	offsetSec := int64(tzOffsetMin) * 60
	tx := applyPointTimeFilter(db.WithContext(ctx).Model(&model.Point{}), startTime, endTime, includeAnomaly)
	var dates []string
	err := tx.Select("DISTINCT date(timestamp + ?, 'unixepoch') AS active_date", offsetSec).
		Order("active_date asc").
		Pluck("active_date", &dates).Error
	if err != nil {
		logrus.WithContext(ctx).WithFields(logrus.Fields{"err": err}).Error("查询日历有记录日期，异常")
		return nil, errors.Errorf("查询日历有记录日期，异常: %+v", err)
	}
	if dates == nil {
		return []string{}, nil
	}
	return dates, nil
}

func StreamPoints(ctx context.Context, startTime, endTime int64, includeAnomaly bool, handle func(point *model.Point) error) error {
	db, err := GetDb(ctx)
	if err != nil {
		return err
	}
	return streamPoints(ctx, db, startTime, endTime, includeAnomaly, false, handle)
}

func StreamLightPoints(ctx context.Context, startTime, endTime int64, includeAnomaly bool, handle func(point *model.Point) error) error {
	db, err := GetDb(ctx)
	if err != nil {
		return err
	}
	return streamPoints(ctx, db, startTime, endTime, includeAnomaly, true, handle)
}

func streamPoints(ctx context.Context, db *gorm.DB, startTime, endTime int64, includeAnomaly, light bool, handle func(point *model.Point) error) error {
	columns := "id, timestamp, latitude, longitude, speed, altitude, accuracy, anomaly"
	if light {
		columns = "id, timestamp, latitude, longitude, anomaly"
	}

	// 按 (timestamp, id) 分批游标拉取并在每批结束后立即归还连接，避免慢速下载长时间占满连接池或阻碍预写日志回收
	var lastTs int64
	var lastId int64
	hasCursor := false

	for {
		tx := applyPointTimeFilter(db.WithContext(ctx).Model(&model.Point{}), startTime, endTime, includeAnomaly)
		if hasCursor {
			tx = tx.Where("(timestamp > ? OR (timestamp = ? AND id > ?))", lastTs, lastTs, lastId)
		}
		var batch []model.Point
		if err := tx.Select(columns).
			Order("timestamp asc, id asc").
			Limit(streamBatchSize).
			Find(&batch).Error; err != nil {
			logrus.WithContext(ctx).WithFields(logrus.Fields{"err": err}).Error("流式查询位置点，异常")
			return errors.Errorf("流式查询位置点，异常: %+v", err)
		}
		if len(batch) == 0 {
			return nil
		}
		for i := range batch {
			if err := handle(&batch[i]); err != nil {
				return err
			}
		}
		last := batch[len(batch)-1]
		lastTs = last.Timestamp
		lastId = last.Id
		hasCursor = true
		if len(batch) < streamBatchSize {
			return nil
		}
	}
}

func applyPointTimeFilter(tx *gorm.DB, startTime, endTime int64, includeAnomaly bool) *gorm.DB {
	if startTime > 0 {
		tx = tx.Where("timestamp >= ?", startTime)
	}
	if endTime > 0 {
		tx = tx.Where("timestamp <= ?", endTime)
	}
	if !includeAnomaly {
		tx = tx.Where("anomaly = ?", false)
	}
	return tx
}
