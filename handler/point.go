package handler

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cellargalaxy/geokeep/model"
	"github.com/cellargalaxy/geokeep/service"
	"github.com/cellargalaxy/go_common/util"
	"github.com/gin-gonic/gin"
	"github.com/sirupsen/logrus"
)

const maxBatchBodyBytes = 16 * 1024 * 1024

func BatchInsertPoints(c *gin.Context) {
	ctx := c.Request.Context()
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBatchBodyBytes)
	var req model.PointBatchInsertReq
	if err := c.ShouldBindJSON(&req); err != nil {
		logrus.WithContext(ctx).WithFields(logrus.Fields{"err": err}).Warn("批量导入位置点，解析请求异常")
		c.JSON(http.StatusOK, util.NewHttpResp(http.StatusBadRequest, "批量导入参数解析失败", nil))
		return
	}
	resp, err := service.IngestPoints(ctx, req.Points)
	c.JSON(http.StatusOK, util.NewHttpRespByErr(resp, err))
}

func ExportPoints(c *gin.Context) {
	ctx := c.Request.Context()
	startTime, err := parseOptionalInt64(c.Query("start_time"))
	if err != nil {
		c.JSON(http.StatusBadRequest, util.NewHttpResp(http.StatusBadRequest, "开始时间参数非法", nil))
		return
	}
	endTime, err := parseOptionalInt64(c.Query("end_time"))
	if err != nil {
		c.JSON(http.StatusBadRequest, util.NewHttpResp(http.StatusBadRequest, "结束时间参数非法", nil))
		return
	}
	includeAnomaly := parseBoolParam(c.Query("include_anomaly"))
	format := strings.ToLower(strings.TrimSpace(c.DefaultQuery("format", model.ExportFormatGpx)))

	if err := service.ValidateExportParams(ctx, startTime, endTime, format); err != nil {
		c.JSON(http.StatusBadRequest, util.NewHttpResp(http.StatusBadRequest, err.Error(), nil))
		return
	}

	var contentType, ext string
	switch format {
	case model.ExportFormatGpx:
		contentType = "application/gpx+xml; charset=utf-8"
		ext = "gpx"
	case model.ExportFormatGeojson:
		contentType = "application/geo+json; charset=utf-8"
		ext = "geojson"
	}

	filename := fmt.Sprintf("geokeep-%s.%s", time.Now().Format("20060102-150405"), ext)
	c.Header("Content-Type", contentType)
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	c.Header("Cache-Control", "no-store")
	c.Header("X-Accel-Buffering", "no")
	c.Status(http.StatusOK)

	if err := service.StreamExportPoints(ctx, startTime, endTime, includeAnomaly, format, c.Writer, c.Writer.Flush); err != nil {
		logrus.WithContext(ctx).WithFields(logrus.Fields{"format": format, "err": err}).Error("流式导出位置点，异常")
	}
}

func parseOptionalInt64(raw string) (int64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, nil
	}
	return strconv.ParseInt(raw, 10, 64)
}

func parseBoolParam(raw string) bool {
	raw = strings.ToLower(strings.TrimSpace(raw))
	return raw == "1" || raw == "true" || raw == "yes"
}
