package main

import (
	"github.com/cellargalaxy/geokeep/config"
	"github.com/cellargalaxy/geokeep/corn"
	"github.com/cellargalaxy/geokeep/handler"
	"github.com/cellargalaxy/geokeep/rdb"
	"github.com/cellargalaxy/go_common/util"
)

func main() {
	ctx := util.GenCtx()
	if err := config.Init(ctx); err != nil {
		panic(err)
	}
	if err := rdb.Init(ctx); err != nil {
		panic(err)
	}
	if err := corn.Init(ctx); err != nil {
		panic(err)
	}
	if err := handler.Init(ctx); err != nil {
		panic(err)
	}
}
