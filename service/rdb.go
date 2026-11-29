package service

import (
	"context"

	"github.com/cellargalaxy/geokeep/service/repo"
)

func Backup(ctx context.Context) error {
	// 必须确认新备份完整落盘后再清理旧备份，避免新备份失败时删掉最后的可用历史备份
	if err := repo.Backup(ctx); err != nil {
		return err
	}
	return repo.ClearBackup(ctx)
}
