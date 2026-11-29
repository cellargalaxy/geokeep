package tool

import (
	"context"

	"github.com/cellargalaxy/geokeep/model"
	"github.com/golang-jwt/jwt"
	"github.com/pkg/errors"
	"github.com/sirupsen/logrus"
)

func SignJwt(ctx context.Context, secret string, claims model.Claims) (string, error) {
	if secret == "" {
		logrus.WithContext(ctx).WithFields(logrus.Fields{}).Error("签发令牌，密钥为空")
		return "", errors.Errorf("签发令牌，密钥为空")
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, &claims)
	signed, err := token.SignedString([]byte(secret))
	if err != nil {
		logrus.WithContext(ctx).WithFields(logrus.Fields{"err": err}).Error("签发令牌，签名异常")
		return "", errors.Errorf("签发令牌，签名异常: %+v", err)
	}
	return signed, nil
}

func ParseJwt(ctx context.Context, secret, tokenStr string) (*model.Claims, error) {
	if secret == "" || tokenStr == "" {
		return nil, errors.Errorf("解析令牌，密钥或令牌为空")
	}
	claims := new(model.Claims)
	token, err := jwt.ParseWithClaims(tokenStr, claims, func(token *jwt.Token) (any, error) {
		if token.Method != jwt.SigningMethodHS256 {
			return nil, errors.Errorf("解析令牌，签名算法不匹配: %v", token.Header["alg"])
		}
		return []byte(secret), nil
	})
	if err != nil || token == nil || !token.Valid {
		logrus.WithContext(ctx).WithFields(logrus.Fields{"err": err}).Warn("解析令牌，无效或已过期")
		return nil, errors.Errorf("解析令牌，无效或已过期")
	}
	return claims, nil
}
