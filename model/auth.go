package model

import (
	"github.com/cellargalaxy/go_common/util"
	"github.com/golang-jwt/jwt"
)

const (
	RoleWrite = "write"
	RoleRead  = "read"
)

type Claims struct {
	jwt.StandardClaims
	Username       string `json:"username"`
	Role           string `json:"role"`
	PasswordDigest string `json:"password_digest"`
}

func (this Claims) String() string {
	this.PasswordDigest = ""
	return util.JsonStruct2Str(this)
}

type LoginReq struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func (this LoginReq) String() string {
	this.Password = ""
	return util.JsonStruct2Str(this)
}

type UserInfo struct {
	Username string `json:"username"`
	Role     string `json:"role"`
	CanWrite bool   `json:"can_write"`
}
