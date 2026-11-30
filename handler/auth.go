package handler

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/cellargalaxy/geokeep/config"
	"github.com/cellargalaxy/geokeep/model"
	"github.com/cellargalaxy/geokeep/service"
	"github.com/cellargalaxy/go_common/util"
	"github.com/gin-gonic/gin"
	"github.com/sirupsen/logrus"
)

const maxLoginBodyBytes = 64 * 1024

func Login(c *gin.Context) {
	ctx := c.Request.Context()
	cfg := config.GetConfig(ctx)
	if loginBan.check(time.Now(), cfg.LoginFailLimit) {
		logrus.WithContext(ctx).WithFields(logrus.Fields{}).Warn("登录校验，封禁中")
		c.JSON(http.StatusOK, util.NewHttpResp(http.StatusTooManyRequests, fmt.Sprintf("登录失败过多，请 %d 分钟后重试", cfg.LoginBanMinute), nil))
		return
	}

	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxLoginBodyBytes)
	var req model.LoginReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusOK, util.NewHttpResp(http.StatusBadRequest, "请求参数解析失败", nil))
		return
	}

	tokenStr, user, err := service.Login(ctx, req)
	if err != nil {
		count := loginBan.fail(time.Now(), time.Duration(cfg.LoginBanMinute)*time.Minute)
		if count >= cfg.LoginFailLimit {
			logrus.WithContext(ctx).WithFields(logrus.Fields{"count": count}).Warn("登录校验，失败过多已封禁")
		}
		c.JSON(http.StatusOK, util.NewHttpResp(http.StatusUnauthorized, err.Error(), nil))
		return
	}

	setAuthCookie(c, tokenStr, cfg.JwtExpireHour*3600)
	c.JSON(http.StatusOK, util.NewHttpRespByErr(user, nil))
}

func Logout(c *gin.Context) {
	setAuthCookie(c, "", -1)
	c.JSON(http.StatusOK, util.NewHttpRespByErr(nil, nil))
}

func Me(c *gin.Context) {
	user, err := service.GetCurrentUser(c.Request.Context())
	c.JSON(http.StatusOK, util.NewHttpRespByErr(user, err))
}

func requireAuth(c *gin.Context) {
	ctx := c.Request.Context()
	tokenStr := extractJwtToken(c)
	if tokenStr == "" {
		abortUnauthorized(c, "未登录或会话已过期")
		return
	}
	claims, err := service.VerifyJwt(ctx, tokenStr)
	if err != nil {
		abortUnauthorized(c, err.Error())
		return
	}
	c.Request = c.Request.WithContext(util.SetClaims(ctx, claims))
	c.Next()
}

func requireWrite(c *gin.Context) {
	claims := util.GetClaims[*model.Claims](c.Request.Context())
	if claims == nil || claims.Role != model.RoleWrite {
		c.Abort()
		c.JSON(http.StatusOK, util.NewHttpResp(http.StatusForbidden, "只读账号无权执行该操作", nil))
		return
	}
	c.Next()
}

func extractJwtToken(c *gin.Context) string {
	if cookie, err := c.Cookie(config.AuthCookieKey); err == nil && strings.TrimSpace(cookie) != "" {
		return strings.TrimSpace(cookie)
	}
	authHeader := strings.TrimSpace(c.GetHeader(util.AuthorizationKey))
	parts := strings.SplitN(authHeader, " ", 2)
	if len(parts) == 2 && strings.EqualFold(parts[0], util.BearerKey) {
		return strings.TrimSpace(parts[1])
	}
	return ""
}

func abortUnauthorized(c *gin.Context, msg string) {
	c.Abort()
	// 导出流接口返回 401 状态码，避免浏览器把鉴权失败响应保存为轨迹文件
	if c.Request.URL.Path == config.PathPointExport {
		c.JSON(http.StatusUnauthorized, util.NewHttpResp(http.StatusUnauthorized, msg, nil))
		return
	}
	c.JSON(http.StatusOK, util.NewHttpResp(http.StatusUnauthorized, msg, nil))
}

func setAuthCookie(c *gin.Context, value string, maxAge int) {
	secure := c.Request.TLS != nil || strings.EqualFold(c.GetHeader("X-Forwarded-Proto"), "https")
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     config.AuthCookieKey,
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
}
