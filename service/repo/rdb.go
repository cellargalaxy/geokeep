package repo

import (
	"context"

	"github.com/cellargalaxy/geokeep/rdb"
)

func Backup(ctx context.Context) error {
	return rdb.Backup(ctx)
}

func ClearBackup(ctx context.Context) error {
	return rdb.ClearBackup(ctx)
}
