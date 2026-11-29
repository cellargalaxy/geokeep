package rdb

import (
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/cellargalaxy/geokeep/config"
	"github.com/cellargalaxy/go_common/util"
	"github.com/ncruces/go-sqlite3/driver"
	"github.com/pkg/errors"
	"github.com/sirupsen/logrus"
	"gorm.io/gorm"
)

const backupFileSuffix = ".db.gz"

func Backup(ctx context.Context) error {
	db, err := GetDb(ctx)
	if err != nil {
		return err
	}
	return backup(ctx, db, config.DbBackupPath)
}
func backup(ctx context.Context, db *gorm.DB, backupDir string) error {
	if backupDir == "" {
		logrus.WithContext(ctx).WithFields(logrus.Fields{}).Error("备份数据库，备份目录为空")
		return errors.Errorf("备份数据库，备份目录为空")
	}
	if err := util.CreateFolderPath(ctx, backupDir); err != nil {
		return err
	}

	stamp := time.Now().UTC().Format("20060102-150405")
	id := util.GenId()
	rawTmpPath := filepath.Join(backupDir, fmt.Sprintf(".%s-%d.db.tmp", stamp, id))
	gzTmpPath := filepath.Join(backupDir, fmt.Sprintf(".%s-%d.db.gz.tmp", stamp, id))
	finalPath := filepath.Join(backupDir, fmt.Sprintf("%s-%d%s", stamp, id, backupFileSuffix))

	// 原始快照副本只在压缩阶段中转，无论成功失败均须清理
	defer util.RemoveFile(ctx, rawTmpPath)

	sqlDb, err := db.DB()
	if err != nil {
		logrus.WithContext(ctx).WithFields(logrus.Fields{"err": err}).Error("备份数据库，获取连接池异常")
		return errors.Errorf("备份数据库，获取连接池异常: %+v", err)
	}
	conn, err := sqlDb.Conn(ctx)
	if err != nil {
		logrus.WithContext(ctx).WithFields(logrus.Fields{"err": err}).Error("备份数据库，获取连接异常")
		return errors.Errorf("备份数据库，获取连接异常: %+v", err)
	}
	defer util.CloseIo(ctx, conn)

	err = conn.Raw(func(driverConn any) error {
		sqliteConn, ok := driverConn.(driver.Conn)
		if !ok {
			return errors.Errorf("连接类型异常: %T", driverConn)
		}
		return sqliteConn.Raw().Backup("main", fmt.Sprintf("file:%s", rawTmpPath))
	})
	if err != nil {
		logrus.WithContext(ctx).WithFields(logrus.Fields{"rawTmpPath": rawTmpPath, "err": err}).Error("备份数据库，在线快照异常")
		return errors.Errorf("备份数据库，在线快照异常: %+v", err)
	}

	if err := compressFileGzip(ctx, rawTmpPath, gzTmpPath); err != nil {
		_ = util.RemoveFile(ctx, gzTmpPath)
		return err
	}
	if err := verifyGzipFile(ctx, gzTmpPath); err != nil {
		_ = util.RemoveFile(ctx, gzTmpPath)
		return err
	}
	if err := os.Rename(gzTmpPath, finalPath); err != nil {
		_ = util.RemoveFile(ctx, gzTmpPath)
		logrus.WithContext(ctx).WithFields(logrus.Fields{"finalPath": finalPath, "err": err}).Error("备份数据库，落盘重命名异常")
		return errors.Errorf("备份数据库，落盘重命名异常: %+v", err)
	}

	logrus.WithContext(ctx).WithFields(logrus.Fields{"finalPath": finalPath}).Info("备份数据库，完成")
	return nil
}

func ClearBackup(ctx context.Context) error {
	return clearBackup(ctx, config.DbBackupPath, config.GetConfig(ctx).DbBackupLimit)
}
func clearBackup(ctx context.Context, backupDir string, limit int) error {
	if backupDir == "" {
		logrus.WithContext(ctx).WithFields(logrus.Fields{}).Error("清理备份，备份目录为空")
		return errors.Errorf("清理备份，备份目录为空")
	}
	if limit <= 0 {
		logrus.WithContext(ctx).WithFields(logrus.Fields{"limit": limit}).Error("清理备份，保留数量非法")
		return errors.Errorf("清理备份，保留数量非法: %d", limit)
	}
	if err := util.CreateFolderPath(ctx, backupDir); err != nil {
		return err
	}

	entries, err := util.ListFile(ctx, backupDir)
	if err != nil {
		return err
	}
	filenames := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), backupFileSuffix) {
			continue
		}
		filenames = append(filenames, entry.Name())
	}
	if len(filenames) <= limit {
		return nil
	}
	sort.Strings(filenames)

	var removeErr error
	removeCount := len(filenames) - limit
	for i := 0; i < removeCount; i++ {
		if err := util.RemoveFile(ctx, filepath.Join(backupDir, filenames[i])); err != nil {
			removeErr = err
		}
	}
	if removeErr != nil {
		return removeErr
	}
	logrus.WithContext(ctx).WithFields(logrus.Fields{"backupDir": backupDir, "count": removeCount}).Info("清理备份，完成")
	return nil
}

func compressFileGzip(ctx context.Context, srcPath, dstPath string) error {
	src, err := os.Open(srcPath)
	if err != nil {
		logrus.WithContext(ctx).WithFields(logrus.Fields{"srcPath": srcPath, "err": err}).Error("压缩备份，打开快照异常")
		return errors.Errorf("压缩备份，打开快照异常: %+v", err)
	}
	defer util.CloseIo(ctx, src)

	dst, err := os.Create(dstPath)
	if err != nil {
		logrus.WithContext(ctx).WithFields(logrus.Fields{"dstPath": dstPath, "err": err}).Error("压缩备份，创建目标文件异常")
		return errors.Errorf("压缩备份，创建目标文件异常: %+v", err)
	}
	gz := gzip.NewWriter(dst)
	if _, err := io.Copy(gz, src); err != nil {
		_ = gz.Close()
		_ = dst.Close()
		logrus.WithContext(ctx).WithFields(logrus.Fields{"dstPath": dstPath, "err": err}).Error("压缩备份，写入压缩流异常")
		return errors.Errorf("压缩备份，写入压缩流异常: %+v", err)
	}
	if err := gz.Close(); err != nil {
		_ = dst.Close()
		logrus.WithContext(ctx).WithFields(logrus.Fields{"dstPath": dstPath, "err": err}).Error("压缩备份，关闭压缩流异常")
		return errors.Errorf("压缩备份，关闭压缩流异常: %+v", err)
	}
	if err := dst.Sync(); err != nil {
		_ = dst.Close()
		logrus.WithContext(ctx).WithFields(logrus.Fields{"dstPath": dstPath, "err": err}).Error("压缩备份，刷盘异常")
		return errors.Errorf("压缩备份，刷盘异常: %+v", err)
	}
	if err := dst.Close(); err != nil {
		logrus.WithContext(ctx).WithFields(logrus.Fields{"dstPath": dstPath, "err": err}).Error("压缩备份，关闭目标文件异常")
		return errors.Errorf("压缩备份，关闭目标文件异常: %+v", err)
	}
	return nil
}

func verifyGzipFile(ctx context.Context, gzPath string) error {
	file, err := os.Open(gzPath)
	if err != nil {
		logrus.WithContext(ctx).WithFields(logrus.Fields{"gzPath": gzPath, "err": err}).Error("校验备份，打开压缩文件异常")
		return errors.Errorf("校验备份，打开压缩文件异常: %+v", err)
	}
	defer util.CloseIo(ctx, file)

	gz, err := gzip.NewReader(file)
	if err != nil {
		logrus.WithContext(ctx).WithFields(logrus.Fields{"gzPath": gzPath, "err": err}).Error("校验备份，读取压缩头异常")
		return errors.Errorf("校验备份，读取压缩头异常: %+v", err)
	}
	defer util.CloseIo(ctx, gz)

	if _, err := io.Copy(io.Discard, gz); err != nil {
		logrus.WithContext(ctx).WithFields(logrus.Fields{"gzPath": gzPath, "err": err}).Error("校验备份，压缩流校验失败")
		return errors.Errorf("校验备份，压缩流校验失败: %+v", err)
	}
	return nil
}
