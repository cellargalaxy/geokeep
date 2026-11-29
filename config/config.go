package config

import (
	"context"
	"strings"
	"sync"

	"github.com/cellargalaxy/geokeep/model"
	"github.com/cellargalaxy/geokeep/tool"
	"github.com/cellargalaxy/go_common/util"
	"github.com/pkg/errors"
	"github.com/sirupsen/logrus"
)

const (
	ConfigPath   = "resource/geokeep.yaml"
	DbPath       = "resource/geokeep.db"
	DbBackupPath = "resource/db_backup"
)

const (
	defaultWriteUsername = "admin"
	defaultReadUsername  = "guest"
	defaultDbBackupCron  = "0 4 * * *"
	defaultDbBackupLimit = 5
	defaultJwtExpireHour = 168
	defaultLoginFailLim  = 5
	defaultLoginBanMin   = 5
	defaultReportFailLim = 20
	defaultReportBanMin  = 5
)

var (
	configLock     sync.RWMutex
	configService  *util.ConfigService[model.Config]
	configOverride *model.Config
)

func Init(ctx context.Context) error {
	return InitWithPath(ctx, ConfigPath)
}

func InitWithPath(ctx context.Context, path string) error {
	configLock.Lock()
	defer configLock.Unlock()

	if configService != nil {
		configService.Stop(ctx)
		configService = nil
	}
	service := util.NewConfigService[model.Config](&ConfigHandler{path: path})
	if err := service.Start(ctx); err != nil {
		return err
	}
	configService = service
	configOverride = nil
	return nil
}

func SetConfigForTest(cfg *model.Config) {
	configLock.Lock()
	defer configLock.Unlock()
	configOverride = cfg
}

func GetConfig(ctx context.Context) model.Config {
	configLock.RLock()
	if configOverride != nil {
		cfg := *configOverride
		configLock.RUnlock()
		return cfg
	}
	service := configService
	configLock.RUnlock()

	if service != nil {
		return service.GetConfig(ctx)
	}
	if err := Init(ctx); err != nil {
		panic(err)
	}
	configLock.RLock()
	defer configLock.RUnlock()
	return configService.GetConfig(ctx)
}

type ConfigHandler struct {
	path string
}

func (this *ConfigHandler) GetPath(ctx context.Context) string {
	if this.path != "" {
		return this.path
	}
	return ConfigPath
}

func (this *ConfigHandler) GetDefault(ctx context.Context) string {
	writePassword, err := tool.GenToken(ctx, 16)
	if err != nil {
		panic(err)
	}
	writePasswordHash, err := tool.HashPassword(ctx, writePassword)
	if err != nil {
		panic(err)
	}
	readPassword, err := tool.GenToken(ctx, 16)
	if err != nil {
		panic(err)
	}
	readPasswordHash, err := tool.HashPassword(ctx, readPassword)
	if err != nil {
		panic(err)
	}
	apiKey, err := tool.GenToken(ctx, 32)
	if err != nil {
		panic(err)
	}
	jwtSecret, err := tool.GenToken(ctx, 32)
	if err != nil {
		panic(err)
	}

	var cfg model.Config
	cfg.WriteUser = model.WriteUser{
		Username:     defaultWriteUsername,
		PasswordHash: writePasswordHash,
		ApiKey:       apiKey,
	}
	cfg.ReadUsers = []model.ReadUser{
		{
			Username:     defaultReadUsername,
			PasswordHash: readPasswordHash,
		},
	}
	cfg.JwtSecret = jwtSecret
	cfg.JwtExpireHour = defaultJwtExpireHour
	cfg.DbBackupCron = defaultDbBackupCron
	cfg.DbBackupLimit = defaultDbBackupLimit
	cfg.LoginFailLimit = defaultLoginFailLim
	cfg.LoginBanMinute = defaultLoginBanMin
	cfg.ReportFailLimit = defaultReportFailLim
	cfg.ReportBanMinute = defaultReportBanMin

	// 首次自动建配置时打印一次初始明文凭据，后续重启不再输出明文密码
	logrus.WithContext(ctx).WithFields(logrus.Fields{
		"configPath":   this.GetPath(ctx),
		"username":     cfg.WriteUser.Username,
		"password":     writePassword,
		"readUsername": defaultReadUsername,
		"readPassword": readPassword,
		"apiKey":       cfg.WriteUser.ApiKey,
	}).Warn("初始化配置，首次启动生成默认凭据")

	return util.YamlStruct2Str(ctx, cfg)
}

func (this *ConfigHandler) Parse(ctx context.Context, text string) (model.Config, error) {
	return parseConfig(ctx, text)
}

func parseConfig(ctx context.Context, text string) (model.Config, error) {
	var cfg model.Config
	err := util.YamlStr2Struct(ctx, text, &cfg)
	if err != nil {
		return cfg, err
	}
	cfg.WriteUser.Username = strings.TrimSpace(cfg.WriteUser.Username)
	cfg.WriteUser.PasswordHash = strings.TrimSpace(cfg.WriteUser.PasswordHash)
	cfg.WriteUser.ApiKey = strings.TrimSpace(cfg.WriteUser.ApiKey)
	cfg.JwtSecret = strings.TrimSpace(cfg.JwtSecret)

	if cfg.WriteUser.Username == "" {
		logrus.WithContext(ctx).WithFields(logrus.Fields{}).Error("加载配置，读写用户名为空")
		return cfg, errors.Errorf("加载配置，读写用户名为空")
	}
	if !tool.IsValidPasswordHash(cfg.WriteUser.PasswordHash) {
		logrus.WithContext(ctx).WithFields(logrus.Fields{"username": cfg.WriteUser.Username}).Error("加载配置，读写用户密码哈希格式非法")
		return cfg, errors.Errorf("加载配置，读写用户密码哈希格式非法")
	}
	if cfg.WriteUser.ApiKey == "" {
		logrus.WithContext(ctx).WithFields(logrus.Fields{}).Error("加载配置，上报访问密钥为空")
		return cfg, errors.Errorf("加载配置，上报访问密钥为空")
	}
	if cfg.JwtSecret == "" {
		logrus.WithContext(ctx).WithFields(logrus.Fields{}).Error("加载配置，会话签名密钥为空")
		return cfg, errors.Errorf("加载配置，会话签名密钥为空")
	}

	seen := map[string]bool{cfg.WriteUser.Username: true}
	for i := range cfg.ReadUsers {
		cfg.ReadUsers[i].Username = strings.TrimSpace(cfg.ReadUsers[i].Username)
		cfg.ReadUsers[i].PasswordHash = strings.TrimSpace(cfg.ReadUsers[i].PasswordHash)
		username := cfg.ReadUsers[i].Username
		if username == "" {
			logrus.WithContext(ctx).WithFields(logrus.Fields{"index": i}).Error("加载配置，只读用户名为空")
			return cfg, errors.Errorf("加载配置，只读用户名为空")
		}
		if seen[username] {
			logrus.WithContext(ctx).WithFields(logrus.Fields{"username": username}).Error("加载配置，用户名重复")
			return cfg, errors.Errorf("加载配置，用户名重复: %s", username)
		}
		if !tool.IsValidPasswordHash(cfg.ReadUsers[i].PasswordHash) {
			logrus.WithContext(ctx).WithFields(logrus.Fields{"username": username}).Error("加载配置，只读用户密码哈希格式非法")
			return cfg, errors.Errorf("加载配置，只读用户密码哈希格式非法: %s", username)
		}
		seen[username] = true
	}

	if cfg.JwtExpireHour <= 0 {
		cfg.JwtExpireHour = defaultJwtExpireHour
	}
	if cfg.DbBackupCron == "" {
		cfg.DbBackupCron = defaultDbBackupCron
	}
	if cfg.DbBackupLimit <= 0 {
		cfg.DbBackupLimit = defaultDbBackupLimit
	}
	if cfg.LoginFailLimit <= 0 {
		cfg.LoginFailLimit = defaultLoginFailLim
	}
	if cfg.LoginBanMinute <= 0 {
		cfg.LoginBanMinute = defaultLoginBanMin
	}
	if cfg.ReportFailLimit <= 0 {
		cfg.ReportFailLimit = defaultReportFailLim
	}
	if cfg.ReportBanMinute <= 0 {
		cfg.ReportBanMinute = defaultReportBanMin
	}

	logrus.WithContext(ctx).WithFields(logrus.Fields{"config": cfg}).Info("加载配置")
	return cfg, nil
}
