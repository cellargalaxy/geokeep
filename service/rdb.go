package service

import (
	"context"

	"github.com/cellargalaxy/geokeep/service/repo"
)

func Backup(ctx context.Context) error {
	return backupAndClear(ctx, repo.Backup, repo.ClearBackup)
}

func backupAndClear(ctx context.Context, doBackup, doClear func(context.Context) error) error {
	// 必须确认新备份完整落盘后再清理旧备份，避免新备份失败时删掉最后的可用历史备份
	if err := doBackup(ctx); err != nil {
		return err
	}
	return doClear(ctx)
}
