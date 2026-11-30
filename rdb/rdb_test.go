package rdb

import (
	"compress/gzip"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cellargalaxy/geokeep/model"
)

func TestDbInsertSelectStreamDeleteAndBackup(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test.db")
	backupDir := filepath.Join(tmpDir, "backups")

	db, err := openDb(ctx, dbPath)
	if err != nil {
		t.Fatalf("openDb failed: %+v", err)
	}
	defer func() {
		sqlDb, _ := db.DB()
		if sqlDb != nil {
			_ = sqlDb.Close()
		}
	}()

	points := []*model.Point{
		{Timestamp: 1700000000, Latitude: 31.23, Longitude: 121.47},
		{Timestamp: 1700000060, Latitude: 31.24, Longitude: 121.48},
		{Timestamp: 1700000060, Latitude: 31.24, Longitude: 121.48}, // duplicate
	}
	inserted, err := insertPointsIgnoreDup(ctx, db, points)
	if err != nil {
		t.Fatalf("insertPointsIgnoreDup failed: %+v", err)
	}
	if inserted != 2 {
		t.Fatalf("expected 2 inserted rows after dedup, got=%d", inserted)
	}

	// 空删除列表必须报错，严禁误删全表
	if _, err := deletePointsByIds(ctx, db, nil); err == nil {
		t.Fatalf("expected error when deleting with empty id list")
	}

	// 日历时区归日校验：UTC 2023-11-14 22:13:20 -> UTC+8 为 2023-11-15 06:13:20
	dates, err := selectActiveDates(ctx, db, 1699900000, 1700100000, 480, true)
	if err != nil {
		t.Fatalf("selectActiveDates failed: %+v", err)
	}
	if len(dates) != 1 || dates[0] != "2023-11-15" {
		t.Fatalf("expected local UTC+8 date 2023-11-15, got=%v", dates)
	}

	// 游标流式读取
	var streamed int
	if err := streamPoints(ctx, db, 0, 0, true, false, func(point *model.Point) error {
		streamed++
		return nil
	}); err != nil {
		t.Fatalf("streamPoints failed: %+v", err)
	}
	if streamed != 2 {
		t.Fatalf("expected 2 streamed points, got=%d", streamed)
	}

	// 校验预写日志模式与忙等待超时生效
	var journalMode string
	if err := db.Raw("PRAGMA journal_mode").Scan(&journalMode).Error; err != nil || !strings.EqualFold(journalMode, "wal") {
		t.Fatalf("expected WAL journal_mode, got=%q err=%+v", journalMode, err)
	}
	var busyTimeout int
	if err := db.Raw("PRAGMA busy_timeout").Scan(&busyTimeout).Error; err != nil || busyTimeout != 10000 {
		t.Fatalf("expected busy_timeout=10000, got=%d err=%+v", busyTimeout, err)
	}

	// 在线热备份 + gzip 校验 + 超限清理
	for i := 0; i < 3; i++ {
		if err := backup(ctx, db, backupDir); err != nil {
			t.Fatalf("backup #%d failed: %+v", i, err)
		}
	}
	if err := clearBackup(ctx, backupDir, 2); err != nil {
		t.Fatalf("clearBackup failed: %+v", err)
	}
	entries, err := os.ReadDir(backupDir)
	if err != nil {
		t.Fatalf("ReadDir failed: %+v", err)
	}
	var latestBackup string
	gzCount := 0
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), backupFileSuffix) {
			gzCount++
			latestBackup = filepath.Join(backupDir, entry.Name())
		}
	}
	if gzCount != 2 {
		t.Fatalf("expected 2 remaining .db.gz backups, got=%d", gzCount)
	}

	// 解压备份并重新用 SQLite 打开，核验快照数据可读且完整
	restoredPath := filepath.Join(tmpDir, "restored.db")
	gzFile, err := os.Open(latestBackup)
	if err != nil {
		t.Fatalf("open backup gz failed: %+v", err)
	}
	defer gzFile.Close()
	gzReader, err := gzip.NewReader(gzFile)
	if err != nil {
		t.Fatalf("gzip.NewReader failed: %+v", err)
	}
	defer gzReader.Close()
	outFile, err := os.Create(restoredPath)
	if err != nil {
		t.Fatalf("create restored db failed: %+v", err)
	}
	if _, err := io.Copy(outFile, gzReader); err != nil {
		_ = outFile.Close()
		t.Fatalf("decompress backup failed: %+v", err)
	}
	if err := outFile.Close(); err != nil {
		t.Fatalf("close restored db failed: %+v", err)
	}
	restoredDb, err := openDb(ctx, restoredPath)
	if err != nil {
		t.Fatalf("open restored backup db failed: %+v", err)
	}
	defer func() {
		s, _ := restoredDb.DB()
		if s != nil {
			_ = s.Close()
		}
	}()
	restoredList, restoredTotal, err := selectPoints(ctx, restoredDb, model.PointInquiry{IncludeAnomaly: true})
	if err != nil || restoredTotal != 2 || len(restoredList) != 2 {
		t.Fatalf("restored backup content mismatch: total=%d len=%d err=%+v", restoredTotal, len(restoredList), err)
	}
}

func TestDbPaginationKeysetStreamingMarkDeleteAndIndexMigration(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "test_full.db")

	db, err := openDb(ctx, dbPath)
	if err != nil {
		t.Fatalf("openDb failed: %+v", err)
	}

	// 模拟旧版冗余索引并在重新打开时验证自动清理与新索引就绪
	if err := db.Exec("CREATE INDEX IF NOT EXISTS idx_point_timestamp ON point(timestamp)").Error; err != nil {
		t.Fatalf("create legacy index failed: %+v", err)
	}
	if err := db.Exec("CREATE INDEX IF NOT EXISTS idx_point_ts_anomaly ON point(timestamp, anomaly)").Error; err != nil {
		t.Fatalf("create legacy composite index failed: %+v", err)
	}
	sqlDb, _ := db.DB()
	_ = sqlDb.Close()

	db, err = openDb(ctx, dbPath)
	if err != nil {
		t.Fatalf("reopenDb failed: %+v", err)
	}
	defer func() {
		s, _ := db.DB()
		if s != nil {
			_ = s.Close()
		}
	}()

	var indexNames []string
	if err := db.Raw("SELECT name FROM sqlite_master WHERE type = 'index' AND tbl_name = 'point'").Scan(&indexNames).Error; err != nil {
		t.Fatalf("query sqlite_master failed: %+v", err)
	}
	indexSet := make(map[string]bool, len(indexNames))
	for _, name := range indexNames {
		indexSet[name] = true
	}
	if indexSet["idx_point_timestamp"] || indexSet["idx_point_ts_anomaly"] {
		t.Fatalf("legacy indexes should be dropped, got=%v", indexNames)
	}
	if !indexSet["idx_point_anomaly_ts"] || !indexSet["idx_point_unique"] {
		t.Fatalf("expected idx_point_anomaly_ts and idx_point_unique, got=%v", indexNames)
	}

	// 插入超过单批流式上限（1000）的 1250 条点位，含同秒多点，验证分批游标不丢不重
	speed := 36.0
	alt := 55.0
	points := make([]*model.Point, 0, 1250)
	for i := 0; i < 1250; i++ {
		ts := int64(1700000000 + (i/3)*10)
		points = append(points, &model.Point{
			Timestamp: ts,
			Latitude:  31.20 + float64(i)*0.0001,
			Longitude: 121.40 + float64(i%3)*0.0001,
			Speed:     &speed,
			Altitude:  &alt,
		})
	}
	inserted, err := insertPointsIgnoreDup(ctx, db, points)
	if err != nil || inserted != 1250 {
		t.Fatalf("insert 1250 points failed: inserted=%d err=%+v", inserted, err)
	}

	// 分页、白名单排序与非法排序拒绝
	pageList, total, err := selectPoints(ctx, db, model.PointInquiry{
		Sort:           model.SortTimestampAsc,
		Page:           2,
		PageSize:       20,
		IncludeAnomaly: true,
	})
	if err != nil || total != 1250 || len(pageList) != 20 {
		t.Fatalf("selectPoints page 2 failed: len=%d total=%d err=%+v", len(pageList), total, err)
	}
	if pageList[0].Timestamp > pageList[len(pageList)-1].Timestamp {
		t.Fatalf("expected ascending timestamps")
	}
	if _, _, err := selectPoints(ctx, db, model.PointInquiry{Sort: "id; drop table point"}); err == nil {
		t.Fatalf("expected invalid sort rejected")
	}

	// 标记异常与幂等二次标记
	marked, err := markPointsAnomaly(ctx, db, []int64{pageList[0].Id, pageList[1].Id})
	if err != nil || marked != 2 {
		t.Fatalf("expected 2 marked anomalies, got=%d err=%+v", marked, err)
	}
	markedAgain, err := markPointsAnomaly(ctx, db, []int64{pageList[0].Id, pageList[1].Id})
	if err != nil || markedAgain != 0 {
		t.Fatalf("expected 0 marked on idempotent repeat, got=%d err=%+v", markedAgain, err)
	}

	// 全字段跨批流式读取（排除 2 个异常点应剩 1248 条）
	seenIds := make(map[int64]bool, 1248)
	var prevTs, prevId int64
	if err := streamPoints(ctx, db, 0, 0, false, false, func(point *model.Point) error {
		if seenIds[point.Id] {
			t.Fatalf("duplicate point id %d in keyset stream", point.Id)
		}
		if point.Timestamp < prevTs || (point.Timestamp == prevTs && point.Id <= prevId) {
			t.Fatalf("out-of-order point in keyset stream: (%d,%d) after (%d,%d)", point.Timestamp, point.Id, prevTs, prevId)
		}
		if point.Speed == nil || *point.Speed != speed {
			t.Fatalf("expected full stream to include speed")
		}
		seenIds[point.Id] = true
		prevTs, prevId = point.Timestamp, point.Id
		return nil
	}); err != nil {
		t.Fatalf("streamPoints multi-batch failed: %+v", err)
	}
	if len(seenIds) != 1248 {
		t.Fatalf("expected 1248 streamed normal points, got=%d", len(seenIds))
	}

	// 轻量字段流式读取（地图查询专用：不加载 speed/altitude/accuracy）
	lightCount := 0
	if err := streamPoints(ctx, db, 0, 0, true, true, func(point *model.Point) error {
		if point.Speed != nil || point.Altitude != nil || point.Accuracy != nil {
			t.Fatalf("expected light stream to omit speed/altitude/accuracy")
		}
		lightCount++
		return nil
	}); err != nil {
		t.Fatalf("streamLightPoints failed: %+v", err)
	}
	if lightCount != 1250 {
		t.Fatalf("expected 1250 light streamed points, got=%d", lightCount)
	}

	// 校验流式游标后续批次通过索引下界直接定位（避免退化为二次方重头扫描）
	var planRows []struct {
		Id      int    `gorm:"column:id"`
		Parent  int    `gorm:"column:parent"`
		NotUsed int    `gorm:"column:notused"`
		Detail  string `gorm:"column:detail"`
	}
	if err := db.Raw(
		"EXPLAIN QUERY PLAN SELECT id, timestamp, latitude, longitude, anomaly FROM point WHERE timestamp <= ? AND anomaly = ? AND timestamp >= ? AND (timestamp > ? OR id > ?) ORDER BY timestamp asc, id asc LIMIT 1000",
		1700999999, false, 1700003330, 1700003330, 1002,
	).Scan(&planRows).Error; err != nil {
		t.Fatalf("EXPLAIN QUERY PLAN failed: %+v", err)
	}
	planDetails := make([]string, 0, len(planRows))
	for _, row := range planRows {
		planDetails = append(planDetails, row.Detail)
	}
	joinedPlan := strings.Join(planDetails, " | ")
	if !strings.Contains(joinedPlan, "idx_point_anomaly_ts") || !strings.Contains(joinedPlan, "timestamp>?") {
		t.Fatalf("expected cursor query to seek via idx_point_anomaly_ts with lower bound, got plan=%q", joinedPlan)
	}

	// 邻居正常点查询与真实删除
	neighbors, err := selectNeighborNormalPoints(ctx, db, 1700000100, 1700000110, 6)
	if err != nil || len(neighbors) == 0 {
		t.Fatalf("selectNeighborNormalPoints failed: len=%d err=%+v", len(neighbors), err)
	}
	deleted, err := deletePointsByIds(ctx, db, []int64{pageList[0].Id, pageList[1].Id})
	if err != nil || deleted != 2 {
		t.Fatalf("deletePointsByIds failed: deleted=%d err=%+v", deleted, err)
	}
}
