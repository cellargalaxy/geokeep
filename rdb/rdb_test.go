package rdb

import (
	"context"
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
	if err := streamPoints(ctx, db, 0, 0, true, func(point *model.Point) error {
		streamed++
		return nil
	}); err != nil {
		t.Fatalf("streamPoints failed: %+v", err)
	}
	if streamed != 2 {
		t.Fatalf("expected 2 streamed points, got=%d", streamed)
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
	gzCount := 0
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), backupFileSuffix) {
			gzCount++
		}
	}
	if gzCount != 2 {
		t.Fatalf("expected 2 remaining .db.gz backups, got=%d", gzCount)
	}
}
