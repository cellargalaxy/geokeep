package handler

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/cellargalaxy/geokeep/config"
	"github.com/cellargalaxy/geokeep/service"
	"github.com/cellargalaxy/go_common/util"
	"github.com/gin-gonic/gin"
	"github.com/sirupsen/logrus"
)

const (
	maxSingleReportBytes = 2 * 1024 * 1024
	maxBatchReportBytes  = 16 * 1024 * 1024
)

func requireApiKey(c *gin.Context) {
	ctx := c.Request.Context()
	cfg := config.GetConfig(ctx)
	if reportBan.check(time.Now(), cfg.ReportFailLimit) {
		logrus.WithContext(ctx).WithFields(logrus.Fields{}).Warn("上报密钥校验，封禁中")
		c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{"error": "too many failed attempts"})
		return
	}

	key := extractReportApiKey(c)
	if !service.VerifyApiKey(ctx, key) {
		count := reportBan.fail(time.Now(), time.Duration(cfg.ReportBanMinute)*time.Minute)
		if count >= cfg.ReportFailLimit {
			logrus.WithContext(ctx).WithFields(logrus.Fields{"count": count}).Warn("上报密钥校验，失败过多已封禁")
		}
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}
	c.Next()
}

func extractReportApiKey(c *gin.Context) string {
	for _, queryKey := range []string{"api_key", "token", "key"} {
		if val := strings.TrimSpace(c.Query(queryKey)); val != "" {
			return val
		}
	}
	authHeader := strings.TrimSpace(c.GetHeader(util.AuthorizationKey))
	parts := strings.SplitN(authHeader, " ", 2)
	if len(parts) == 2 && strings.EqualFold(parts[0], util.BearerKey) {
		if val := strings.TrimSpace(parts[1]); val != "" {
			return val
		}
	}
	if val := strings.TrimSpace(c.GetHeader("X-API-Key")); val != "" {
		return val
	}
	// OwnTracks HTTP 客户端常通过基础认证密码位携带上报密钥
	if _, password, ok := c.Request.BasicAuth(); ok && strings.TrimSpace(password) != "" {
		return strings.TrimSpace(password)
	}
	return ""
}

func ReportOwntracks(c *gin.Context) {
	ctx := c.Request.Context()
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxSingleReportBytes)
	body, err := io.ReadAll(c.Request.Body)
	if err != nil {
		logrus.WithContext(ctx).WithFields(logrus.Fields{"err": err}).Warn("OwnTracks 上报，读取请求体异常")
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
		return
	}
	if err := service.IngestOwntracks(ctx, body); err != nil {
		if errors.Is(err, service.ErrInvalidPayload) {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	// OwnTracks 客户端要求成功响应为空 JSON 数组
	c.JSON(http.StatusOK, []any{})
}

func ReportOverland(c *gin.Context) {
	ctx := c.Request.Context()
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBatchReportBytes)
	body, err := io.ReadAll(c.Request.Body)
	if err != nil {
		logrus.WithContext(ctx).WithFields(logrus.Fields{"err": err}).Warn("Overland 上报，读取请求体异常")
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
		return
	}
	if err := service.IngestOverland(ctx, body); err != nil {
		if errors.Is(err, service.ErrInvalidPayload) {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	// Overland 客户端严格要求返回 {"result":"ok"} 才清空本地待发队列
	c.JSON(http.StatusCreated, gin.H{"result": "ok"})
}

func ReportTraccar(c *gin.Context) {
	ctx := c.Request.Context()
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxSingleReportBytes)

	params := make(map[string]string)
	for key, values := range c.Request.URL.Query() {
		if len(values) > 0 {
			params[key] = values[0]
		}
	}

	var body []byte
	contentType := strings.ToLower(c.GetHeader("Content-Type"))
	if strings.Contains(contentType, "application/x-www-form-urlencoded") || strings.Contains(contentType, "multipart/form-data") {
		var parseErr error
		if strings.Contains(contentType, "multipart/form-data") {
			parseErr = c.Request.ParseMultipartForm(maxSingleReportBytes)
		} else {
			parseErr = c.Request.ParseForm()
		}
		if parseErr != nil {
			logrus.WithContext(ctx).WithFields(logrus.Fields{"err": parseErr}).Warn("Traccar 上报，解析表单异常")
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
			return
		}
		for key, values := range c.Request.PostForm {
			if len(values) > 0 {
				params[key] = values[0]
			}
		}
	} else {
		var err error
		body, err = io.ReadAll(c.Request.Body)
		if err != nil {
			logrus.WithContext(ctx).WithFields(logrus.Fields{"err": err}).Warn("Traccar 上报，读取请求体异常")
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
			return
		}
	}

	accepted, err := service.IngestTraccar(ctx, params, body)
	if err != nil {
		if errors.Is(err, service.ErrInvalidPayload) {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if !accepted {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "invalid payload"})
		return
	}
	c.JSON(http.StatusOK, []any{})
}
