package service

import (
	"context"
	"crypto/subtle"
	"strings"
	"time"

	"github.com/cellargalaxy/geokeep/config"
	"github.com/cellargalaxy/geokeep/model"
	"github.com/cellargalaxy/geokeep/tool"
	"github.com/cellargalaxy/go_common/util"
	"github.com/golang-jwt/jwt"
	"github.com/pkg/errors"
	"github.com/sirupsen/logrus"
)

func Login(ctx context.Context, req model.LoginReq) (string, model.UserInfo, error) {
	username := strings.TrimSpace(req.Username)
	if username == "" || req.Password == "" {
		logrus.WithContext(ctx).WithFields(logrus.Fields{"username": username}).Warn("登录校验，用户名或密码为空")
		return "", model.UserInfo{}, errors.Errorf("用户名或密码错误")
	}

	cfg := config.GetConfig(ctx)
	role, passwordHash, found := findConfigUser(cfg, username)
	if !found || !tool.VerifyPassword(req.Password, passwordHash) {
		logrus.WithContext(ctx).WithFields(logrus.Fields{"username": username}).Warn("登录校验，凭据不匹配")
		return "", model.UserInfo{}, errors.Errorf("用户名或密码错误")
	}

	now := time.Now()
	expiresAt := now.Add(time.Duration(cfg.JwtExpireHour) * time.Hour)
	claims := model.Claims{
		StandardClaims: jwt.StandardClaims{
			Subject:   username,
			IssuedAt:  now.Unix(),
			ExpiresAt: expiresAt.Unix(),
		},
		Username:       username,
		Role:           role,
		PasswordDigest: tool.PasswordDigest(passwordHash),
	}
	tokenStr, err := tool.SignJwt(ctx, cfg.JwtSecret, claims)
	if err != nil {
		return "", model.UserInfo{}, err
	}

	user := model.UserInfo{
		Username: username,
		Role:     role,
		CanWrite: role == model.RoleWrite,
	}
	logrus.WithContext(ctx).WithFields(logrus.Fields{"username": username, "role": role}).Info("登录校验，完成")
	return tokenStr, user, nil
}

func VerifyJwt(ctx context.Context, tokenStr string) (*model.Claims, error) {
	cfg := config.GetConfig(ctx)
	claims, err := tool.ParseJwt(ctx, cfg.JwtSecret, tokenStr)
	if err != nil {
		return nil, err
	}
	role, passwordHash, found := findConfigUser(cfg, claims.Username)
	if !found || role != claims.Role {
		logrus.WithContext(ctx).WithFields(logrus.Fields{"username": claims.Username}).Warn("会话校验，账号已变更或移除")
		return nil, errors.Errorf("会话已失效，请重新登录")
	}
	expectedDigest := tool.PasswordDigest(passwordHash)
	if subtle.ConstantTimeCompare([]byte(claims.PasswordDigest), []byte(expectedDigest)) != 1 {
		logrus.WithContext(ctx).WithFields(logrus.Fields{"username": claims.Username}).Warn("会话校验，密码已修改")
		return nil, errors.Errorf("会话已失效，请重新登录")
	}
	return claims, nil
}

func VerifyApiKey(ctx context.Context, key string) bool {
	expected := config.GetConfig(ctx).WriteUser.ApiKey
	if key == "" || expected == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(key), []byte(expected)) == 1
}

func GetCurrentUser(ctx context.Context) (model.UserInfo, error) {
	claims := util.GetClaims[*model.Claims](ctx)
	if claims == nil {
		return model.UserInfo{}, errors.Errorf("未登录")
	}
	return model.UserInfo{
		Username: claims.Username,
		Role:     claims.Role,
		CanWrite: claims.Role == model.RoleWrite,
	}, nil
}

func findConfigUser(cfg model.Config, username string) (role string, passwordHash string, found bool) {
	if cfg.WriteUser.Username == username {
		return model.RoleWrite, cfg.WriteUser.PasswordHash, true
	}
	for _, user := range cfg.ReadUsers {
		if user.Username == username {
			return model.RoleRead, user.PasswordHash, true
		}
	}
	return "", "", false
}
