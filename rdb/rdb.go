package rdb

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"

	"github.com/cellargalaxy/geokeep/config"
	"github.com/cellargalaxy/geokeep/model"
	"github.com/cellargalaxy/go_common/util"
	"github.com/ncruces/go-sqlite3"
	"github.com/ncruces/go-sqlite3/driver"
	"github.com/ncruces/go-sqlite3/gormlite"
	"github.com/pkg/errors"
	"github.com/sirupsen/logrus"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

var (
	dbLock     sync.RWMutex
	dbInstance *gorm.DB
)

func Init(ctx context.Context) error {
	return InitWithPath(ctx, config.DbPath)
}

func InitWithPath(ctx context.Context, dbPath string) error {
	dbLock.Lock()
	defer dbLock.Unlock()

	if dbInstance != nil {
		_ = util.CloseDb(ctx, dbInstance)
		dbInstance = nil
	}
	db, err := openDb(ctx, dbPath)
	if err != nil {
		return err
	}
	dbInstance = db
	return nil
}

func Close(ctx context.Context) error {
	dbLock.Lock()
	defer dbLock.Unlock()

	if dbInstance == nil {
		return nil
	}
	err := util.CloseDb(ctx, dbInstance)
	dbInstance = nil
	return err
}

func GetDb(ctx context.Context) (*gorm.DB, error) {
	dbLock.RLock()
	if dbInstance != nil {
		db := dbInstance
		dbLock.RUnlock()
		return db, nil
	}
	dbLock.RUnlock()

	dbLock.Lock()
	defer dbLock.Unlock()
	if dbInstance != nil {
		return dbInstance, nil
	}
	db, err := openDb(ctx, config.DbPath)
	if err != nil {
		return nil, err
	}
	dbInstance = db
	return dbInstance, nil
}

func openDb(ctx context.Context, dbPath string) (*gorm.DB, error) {
	if dbPath == "" {
		logrus.WithContext(ctx).WithFields(logrus.Fields{}).Error("打开数据库，路径为空")
		return nil, errors.Errorf("打开数据库，路径为空")
	}
	dir := filepath.Dir(dbPath)
	if dir != "" && dir != "." {
		if err := util.CreateFolderPath(ctx, dir); err != nil {
			return nil, err
		}
	}

	dsn := fmt.Sprintf("file:%s?_txlock=immediate", dbPath)
	sqlDb, err := driver.Open(dsn, func(conn *sqlite3.Conn) error {
		return conn.Exec("PRAGMA busy_timeout=10000;PRAGMA synchronous=NORMAL;PRAGMA temp_store=MEMORY;")
	})
	if err != nil {
		logrus.WithContext(ctx).WithFields(logrus.Fields{"dbPath": dbPath, "err": err}).Error("打开数据库，异常")
		return nil, errors.Errorf("打开数据库，异常: %+v", err)
	}
	sqlDb.SetMaxOpenConns(16)
	sqlDb.SetMaxIdleConns(4)

	gormDb, err := gorm.Open(gormlite.OpenDB(sqlDb), &gorm.Config{
		NamingStrategy: schema.NamingStrategy{SingularTable: true},
		Logger:         util.NewDefaultGormLog(),
	})
	if err != nil {
		util.CloseIo(ctx, sqlDb)
		logrus.WithContext(ctx).WithFields(logrus.Fields{"dbPath": dbPath, "err": err}).Error("打开数据库，初始化 ORM 异常")
		return nil, errors.Errorf("打开数据库，初始化 ORM 异常: %+v", err)
	}

	if err := gormDb.WithContext(ctx).Exec("PRAGMA journal_mode=WAL;").Error; err != nil {
		_ = util.CloseDb(ctx, gormDb)
		logrus.WithContext(ctx).WithFields(logrus.Fields{"dbPath": dbPath, "err": err}).Error("打开数据库，开启预写日志模式异常")
		return nil, errors.Errorf("打开数据库，开启预写日志模式异常: %+v", err)
	}

	if err := gormDb.WithContext(ctx).AutoMigrate(&model.Point{}); err != nil {
		_ = util.CloseDb(ctx, gormDb)
		logrus.WithContext(ctx).WithFields(logrus.Fields{"dbPath": dbPath, "err": err}).Error("打开数据库，自动建表异常")
		return nil, errors.Errorf("打开数据库，自动建表异常: %+v", err)
	}

	// 清理旧版冗余单列索引与列序不佳的联合索引，统一由 (anomaly, timestamp) 索引承载
	for _, dropStmt := range []string{
		"DROP INDEX IF EXISTS idx_point_timestamp",
		"DROP INDEX IF EXISTS idx_point_ts_anomaly",
	} {
		if err := gormDb.WithContext(ctx).Exec(dropStmt).Error; err != nil {
			logrus.WithContext(ctx).WithFields(logrus.Fields{"sql": dropStmt, "err": err}).Warn("打开数据库，清理旧索引异常")
		}
	}

	logrus.WithContext(ctx).WithFields(logrus.Fields{"dbPath": dbPath}).Info("打开数据库，完成")
	return gormDb, nil
}
