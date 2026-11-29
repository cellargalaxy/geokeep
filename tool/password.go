package tool

import (
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"math/big"
	"strconv"
	"strings"

	"github.com/pkg/errors"
	"github.com/sirupsen/logrus"
)

const (
	passwordScheme        = "pbkdf2_sha256"
	passwordIterations    = 100000
	passwordMinIterations = 10000
	passwordMaxIterations = 1000000
	passwordSaltBytes     = 16
	passwordKeyBytes      = 32

	TokenLen     = 24
	TokenMinLen  = 12
	tokenDigits  = "23456789"
	tokenLetters = "abcdefghijkmnopqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ"
)

func HashPassword(ctx context.Context, password string) (string, error) {
	if password == "" {
		logrus.WithContext(ctx).WithFields(logrus.Fields{}).Error("生成密码哈希，密码为空")
		return "", errors.Errorf("生成密码哈希，密码为空")
	}
	salt := make([]byte, passwordSaltBytes)
	if _, err := rand.Read(salt); err != nil {
		logrus.WithContext(ctx).WithFields(logrus.Fields{"err": err}).Error("生成密码哈希，随机盐异常")
		return "", errors.Errorf("生成密码哈希，随机盐异常: %+v", err)
	}
	derived, err := pbkdf2.Key(sha256.New, password, salt, passwordIterations, passwordKeyBytes)
	if err != nil {
		logrus.WithContext(ctx).WithFields(logrus.Fields{"err": err}).Error("生成密码哈希，派生密钥异常")
		return "", errors.Errorf("生成密码哈希，派生密钥异常: %+v", err)
	}
	return fmt.Sprintf("%s$%d$%s$%s", passwordScheme, passwordIterations, hex.EncodeToString(salt), hex.EncodeToString(derived)), nil
}

func VerifyPassword(password, encoded string) bool {
	if password == "" || encoded == "" {
		return false
	}
	parts := strings.Split(encoded, "$")
	if len(parts) != 4 || parts[0] != passwordScheme {
		return false
	}
	iterations, err := strconv.Atoi(parts[1])
	if err != nil || iterations < passwordMinIterations || iterations > passwordMaxIterations {
		return false
	}
	salt, err := hex.DecodeString(parts[2])
	if err != nil || len(salt) == 0 {
		return false
	}
	expected, err := hex.DecodeString(parts[3])
	if err != nil || len(expected) == 0 {
		return false
	}
	derived, err := pbkdf2.Key(sha256.New, password, salt, iterations, len(expected))
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(derived, expected) == 1
}

func IsValidPasswordHash(encoded string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 4 || parts[0] != passwordScheme {
		return false
	}
	iterations, err := strconv.Atoi(parts[1])
	if err != nil || iterations < passwordMinIterations || iterations > passwordMaxIterations {
		return false
	}
	salt, err := hex.DecodeString(parts[2])
	if err != nil || len(salt) < 8 {
		return false
	}
	hash, err := hex.DecodeString(parts[3])
	if err != nil || len(hash) < 16 {
		return false
	}
	return true
}

func PasswordDigest(passwordHash string) string {
	sum := sha256.Sum256([]byte(passwordHash))
	return hex.EncodeToString(sum[:8])
}

func GenToken(ctx context.Context, length int) (string, error) {
	if length < TokenMinLen {
		length = TokenMinLen
	}
	runes := []rune(tokenLetters + tokenDigits)
	for {
		token := make([]rune, length)
		for i := range token {
			index, err := rand.Int(rand.Reader, big.NewInt(int64(len(runes))))
			if err != nil {
				logrus.WithContext(ctx).WithFields(logrus.Fields{"err": err}).Error("生成口令，随机数异常")
				return "", errors.Errorf("生成口令，随机数异常: %+v", err)
			}
			token[i] = runes[index.Int64()]
		}
		if CheckToken(ctx, string(token)) == nil {
			return string(token), nil
		}
	}
}

func CheckToken(ctx context.Context, token string) error {
	if len([]rune(token)) < TokenMinLen {
		logrus.WithContext(ctx).WithFields(logrus.Fields{"len": len([]rune(token))}).Warn("校验口令，长度不足")
		return errors.Errorf("校验口令，长度不足%d位", TokenMinLen)
	}
	if strings.Contains(token, " ") {
		logrus.WithContext(ctx).WithFields(logrus.Fields{}).Warn("校验口令，不能包含空格")
		return errors.Errorf("校验口令，不能包含空格")
	}
	var hasDigit, hasOther bool
	for _, char := range token {
		if '0' <= char && char <= '9' {
			hasDigit = true
		} else {
			hasOther = true
		}
	}
	if !hasDigit || !hasOther {
		logrus.WithContext(ctx).WithFields(logrus.Fields{}).Warn("校验口令，不能为纯数字或纯字母")
		return errors.Errorf("校验口令，不能为纯数字或纯字母")
	}
	return nil
}
