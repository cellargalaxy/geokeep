package model

import (
	"github.com/cellargalaxy/go_common/util"
)

const ServerName = "geokeep"

func init() {
	util.Init(ServerName)
}

type WriteUser struct {
	Username     string `json:"username" yaml:"username"`
	PasswordHash string `json:"-" yaml:"password_hash"`
	ApiKey       string `json:"-" yaml:"api_key"`
}

type ReadUser struct {
	Username     string `json:"username" yaml:"username"`
	PasswordHash string `json:"-" yaml:"password_hash"`
}

type Config struct {
	WriteUser       WriteUser  `json:"write_user" yaml:"write_user"`
	ReadUsers       []ReadUser `json:"read_users" yaml:"read_users"`
	JwtSecret       string     `json:"-" yaml:"jwt_secret"`
	JwtExpireHour   int        `json:"jwt_expire_hour" yaml:"jwt_expire_hour"`
	DbBackupCron    string     `json:"db_backup_cron" yaml:"db_backup_cron"`
	DbBackupLimit   int        `json:"db_backup_limit" yaml:"db_backup_limit"`
	LoginFailLimit  int        `json:"login_fail_limit" yaml:"login_fail_limit"`
	LoginBanMinute  int        `json:"login_ban_minute" yaml:"login_ban_minute"`
	ReportFailLimit int        `json:"report_fail_limit" yaml:"report_fail_limit"`
	ReportBanMinute int        `json:"report_ban_minute" yaml:"report_ban_minute"`
}

func (this Config) String() string {
	return util.JsonStruct2Str(this)
}
