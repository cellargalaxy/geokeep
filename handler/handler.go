package handler

import (
	"context"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"time"

	"github.com/cellargalaxy/geokeep/config"
	"github.com/cellargalaxy/geokeep/service"
	"github.com/cellargalaxy/geokeep/static"
	"github.com/cellargalaxy/go_common/util"
	"github.com/gin-gonic/gin"
	"github.com/pkg/errors"
	"github.com/sirupsen/logrus"
)

const (
	maxQueryBodyBytes  = 64 * 1024
	maxDeleteBodyBytes = 1 * 1024 * 1024
)

func Init(ctx context.Context) error {
	engine := NewEngine(ctx)
	addr := strings.TrimSpace(os.Getenv("LISTEN_ADDR"))
	if addr == "" {
		addr = config.ListenAddress
	}
	err := engine.Run(addr)
	if err != nil {
		logrus.WithContext(ctx).WithFields(logrus.Fields{"addr": addr, "err": err}).Error("服务启动，异常")
		return errors.Errorf("服务启动，异常: %+v", err)
	}
	return nil
}

func NewEngine(ctx context.Context) *gin.Engine {
	// 使用自定义脱敏访问日志替代 gin.Default() 与 util.GinLog，防止上报接口网址参数中的 api_key 明文落盘
	engine := gin.New()
	engine.Use(gin.Recovery())
	engine.Use(ginLogRedacted)

	// 纯内存探活，不查数据库
	engine.GET(util.PathPing, util.GinPing)

	// 认证接口
	engine.POST(config.PathAuthLogin, Login)
	engine.POST(config.PathAuthLogout, Logout)
	engine.GET(config.PathAuthMe, requireAuth, Me)

	// 数据查询、导出与写入接口
	engine.POST(config.PathPointSelect, requireAuth, limitBodyBytes(maxQueryBodyBytes), util.NewGinPost("位置点查询", service.SelectPoints))
	engine.POST(config.PathPointMap, requireAuth, limitBodyBytes(maxQueryBodyBytes), util.NewGinPost("地图轨迹查询", service.QueryMap))
	engine.POST(config.PathPointCalendar, requireAuth, limitBodyBytes(maxQueryBodyBytes), util.NewGinPost("日历高亮查询", service.QueryCalendar))
	engine.GET(config.PathPointExport, requireAuth, ExportPoints)
	engine.POST(config.PathPointBatch, requireAuth, requireWrite, BatchInsertPoints)
	engine.POST(config.PathPointDelete, requireAuth, requireWrite, limitBodyBytes(maxDeleteBodyBytes), util.NewGinPost("位置点批量删除", service.DeletePoints))

	// 第三方定位应用上报接口（独立限流与协议返回）
	engine.POST(config.PathReportOwntracks, requireApiKey, ReportOwntracks)
	engine.POST(config.PathReportOverland, requireApiKey, ReportOverland)
	engine.POST(config.PathReportTraccar, requireApiKey, ReportTraccar)
	engine.GET(config.PathReportTraccar, requireApiKey, ReportTraccar)

	// 内嵌前端静态资源与单页回退
	distFS, err := static.DistFS()
	if err != nil {
		panic(err)
	}
	fileServer := http.FileServer(http.FS(distFS))
	engine.NoRoute(func(c *gin.Context) {
		reqPath := c.Request.URL.Path
		if strings.HasPrefix(reqPath, "/api/") {
			c.JSON(http.StatusNotFound, util.NewHttpResp(http.StatusNotFound, "接口不存在", nil))
			return
		}
		cleanPath := strings.TrimPrefix(path.Clean("/"+reqPath), "/")
		if cleanPath != "" && fileExists(distFS, cleanPath) {
			if strings.HasPrefix(cleanPath, "assets/") {
				c.Header("Cache-Control", "public, max-age=31536000, immutable")
			} else {
				c.Header("Cache-Control", "max-age=600")
			}
			fileServer.ServeHTTP(c.Writer, c.Request)
			return
		}
		indexBytes, readErr := fs.ReadFile(distFS, "index.html")
		if readErr != nil {
			c.String(http.StatusNotFound, "frontend not built")
			return
		}
		c.Header("Cache-Control", "no-cache")
		c.Data(http.StatusOK, "text/html; charset=utf-8", indexBytes)
	})

	return engine
}

func limitBodyBytes(maxBytes int64) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBytes)
		c.Next()
	}
}

func fileExists(fsys fs.FS, name string) bool {
	info, err := fs.Stat(fsys, name)
	return err == nil && !info.IsDir()
}

func ginLogRedacted(c *gin.Context) {
	startTime := time.Now()
	c.Next()
	ctx := c.Request.Context()
	consume := time.Since(startTime)
	cip := c.ClientIP()
	method := c.Request.Method
	uri := redactRequestURI(c.Request.RequestURI)
	status := c.Writer.Status()
	fields := logrus.Fields{"cip": cip, "method": method, "uri": uri, "status": status, "consume": consume}
	if status == http.StatusOK {
		logrus.WithContext(ctx).WithFields(fields).Info()
	} else if status >= 500 {
		logrus.WithContext(ctx).WithFields(fields).Error()
	} else {
		logrus.WithContext(ctx).WithFields(fields).Warn()
	}
}

func redactRequestURI(rawURI string) string {
	idx := strings.IndexByte(rawURI, '?')
	if idx < 0 {
		return rawURI
	}
	parsed, err := url.ParseQuery(rawURI[idx+1:])
	if err != nil {
		return rawURI[:idx] + "?<redacted>"
	}
	changed := false
	for key := range parsed {
		lower := strings.ToLower(key)
		if lower == "api_key" || lower == "token" || lower == "key" || lower == "authorization" {
			parsed.Set(key, "***")
			changed = true
		}
	}
	if !changed {
		return rawURI
	}
	return rawURI[:idx] + "?" + parsed.Encode()
}
