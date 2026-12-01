package corn

import (
	"context"

	"github.com/cellargalaxy/geokeep/config"
	"github.com/cellargalaxy/geokeep/service"
	"github.com/cellargalaxy/go_common/util"
	"github.com/robfig/cron/v3"
	"github.com/sirupsen/logrus"
)

func Init(ctx context.Context) error {
	cronExpr := config.GetConfig(ctx).DbBackupCron
	scheduler, err := newBackupScheduler(cronExpr)
	if err != nil {
		return err
	}
	scheduler.Start()
	logrus.WithContext(ctx).WithFields(logrus.Fields{"dbBackupCron": cronExpr}).Info("定时任务，备份数据库")
	return nil
}

func newBackupScheduler(cronExpr string) (*cron.Cron, error) {
	scheduler := cron.New()
	if _, err := scheduler.AddJob(cronExpr, new(BackupDbJob)); err != nil {
		return nil, err
	}
	return scheduler, nil
}

type BackupDbJob struct {
}

func (this *BackupDbJob) Run() {
	ctx := util.GenCtx()
	if err := service.Backup(ctx); err != nil {
		logrus.WithContext(ctx).WithFields(logrus.Fields{"err": err}).Error("定时任务，备份数据库异常")
	}
}
