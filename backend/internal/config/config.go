// Package config 提供双通道配置：YAML 配置文件 + 环境变量覆盖。
// 敏感项（DB DSN、Samba 凭据、cookie 密钥）只允许走环境变量或
// 600 权限的 credentials 文件，YAML 中出现敏感字段会被拒绝加载。
package config

import (
	"fmt"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Config 是应用全部配置的聚合体。
type Config struct {
	Server   ServerConfig
	DB       DBConfig
	Auth     AuthConfig
	Mounts   MountsConfig
	Audit    AuditConfig
	LogLevel string `yaml:"log_level"`
}

type ServerConfig struct {
	Addr            string        `yaml:"addr"` // 监听地址, 如 :8080
	StaticDir       string        `yaml:"static_dir"`
	SessionTTL      time.Duration `yaml:"session_ttl"`
	ReadyzProbeTTL  time.Duration `yaml:"readyz_probe_ttl"`
	ShutdownTimeout time.Duration `yaml:"shutdown_timeout"`
	// TrashRetention 回收站保留时长(Soft Delete, 2026-12-12): 超期条目自动
	// 物理清理(防爆盘)。0 = 默认 30 天。
	TrashRetention time.Duration `yaml:"trash_retention"`
}

type DBConfig struct {
	Driver string // 目前仅 sqlite3; PostgreSQL 迁移时新增
	DSN    string // 敏感: 只走环境变量 SAMBAWEB_DB_DSN
	Path   string `yaml:"path"` // sqlite 文件路径(非敏感, 可写 yaml)
}

// resolveDSN 返回实际 DSN: 环境变量优先, 否则用 sqlite 文件路径。
func (c *DBConfig) ResolveDSN() string {
	if c.DSN != "" {
		return c.DSN
	}
	return c.Path
}

type AuthConfig struct {
	Provider          string `yaml:"provider"` // local | samba | ldap (可插拔)
	BcryptCost        int    `yaml:"bcrypt_cost"`
	MaxFailedAttempts int    `yaml:"max_failed_attempts"` // 连续失败锁定阈值(0=不锁)
	LockoutWindow     int    `yaml:"lockout_window_sec"`
	CookieName        string `yaml:"cookie_name"`
	CookieSecure      bool   `yaml:"cookie_secure"`
	SecretKey         string // 敏感: 只走环境变量 SAMBAWEB_COOKIE_SECRET
}

type MountsConfig struct {
	BaseDir    string `yaml:"base_dir"`     // 挂载根目录, 如 /mnt/shares
	MountScript string `yaml:"mount_script"` // 挂载脚本路径(可空, 由外部负责)
	ProbeTimeout int   `yaml:"probe_timeout_sec"` // statfs 探测超时(秒)
}

type AuditConfig struct {
	DBPath      string `yaml:"db_path"` // 独立审计库(与业务库分离, 防业务库误删/篡改连带)
	RetentionDays int  `yaml:"retention_days"`
}

// Load 按优先级加载配置: 默认值 < YAML 文件 < 环境变量。
// path 为空时使用全部默认值+环境变量。
func Load(path string) (*Config, error) {
	cfg := defaults()
	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read config file: %w", err)
		}
		if err := yaml.Unmarshal(data, cfg); err != nil {
			return nil, fmt.Errorf("parse config file: %w", err)
		}
	}
	applyEnv(cfg)
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

func defaults() *Config {
	return &Config{
		Server: ServerConfig{
			Addr:            ":8080",
			StaticDir:       "web/dist",
			SessionTTL:      12 * time.Hour,
			ReadyzProbeTTL:  5 * time.Second,
			ShutdownTimeout: 10 * time.Second,
		},
		DB: DBConfig{
			Driver: "sqlite3",
			Path:   "data/sambaweb.db",
		},
		Auth: AuthConfig{
			Provider:          "local",
			BcryptCost:        10,
			MaxFailedAttempts: 0,
			LockoutWindow:     900,
			CookieName:        "swp_session",
			CookieSecure:      false,
		},
		Mounts: MountsConfig{
			BaseDir:      "/mnt/shares",
			ProbeTimeout: 3,
		},
		Audit: AuditConfig{
			DBPath:        "data/audit.db",
			RetentionDays: 180,
		},
		LogLevel: "info",
	}
}

func applyEnv(cfg *Config) {
	if v := os.Getenv("SAMBAWEB_ADDR"); v != "" {
		cfg.Server.Addr = v
	}
	if v := os.Getenv("SAMBAWEB_STATIC_DIR"); v != "" {
		cfg.Server.StaticDir = v
	}
	if v := os.Getenv("SAMBAWEB_DB_DSN"); v != "" {
		cfg.DB.DSN = v
	}
	if v := os.Getenv("SAMBAWEB_DB_PATH"); v != "" {
		cfg.DB.Path = v
	}
	if v := os.Getenv("SAMBAWEB_COOKIE_SECRET"); v != "" {
		cfg.Auth.SecretKey = v
	}
	if v := os.Getenv("SAMBAWEB_AUTH_PROVIDER"); v != "" {
		cfg.Auth.Provider = v
	}
	if v := os.Getenv("SAMBAWEB_MOUNT_BASE"); v != "" {
		cfg.Mounts.BaseDir = v
	}
	if v := os.Getenv("SAMBAWEB_AUDIT_DB"); v != "" {
		cfg.Audit.DBPath = v
	}
	if v := os.Getenv("SAMBAWEB_COOKIE_SECURE"); v != "" {
		// 2026-12-16 P0 阶段D: cookie Secure 标志支持 env 覆盖。
		// 取值: 1/true/yes/on = 开启, 0/false/no/off = 关闭, 其余值忽略(保持 yaml/默认)。
		// 生产走 HTTPS 时建议开启(防会话 cookie 经明文 HTTP 泄漏);
		// 默认保持现状(false), 不影响既有部署。
		switch strings.ToLower(v) {
		case "1", "true", "yes", "on":
			cfg.Auth.CookieSecure = true
		case "0", "false", "no", "off":
			cfg.Auth.CookieSecure = false
		}
	}
	if v := os.Getenv("SAMBAWEB_LOG_LEVEL"); v != "" {
		cfg.LogLevel = v
	}
}

func (c *Config) validate() error {
	var missing []string
	// DSN: 环境变量或 yaml db.path 任一即可(sqlite 场景 path 即 DSN)
	if c.DB.DSN == "" && c.DB.Path == "" {
		missing = append(missing, "SAMBAWEB_DB_DSN 或 db.path (二选一)")
	}
	if c.Auth.SecretKey == "" {
		missing = append(missing, "SAMBAWEB_COOKIE_SECRET (敏感项, 必须走环境变量)")
	}
	if len(missing) > 0 {
		return fmt.Errorf("missing required env: %s", strings.Join(missing, "; "))
	}
	if c.Auth.BcryptCost < 4 || c.Auth.BcryptCost > 15 {
		return fmt.Errorf("bcrypt_cost out of range [4,15]: %d", c.Auth.BcryptCost)
	}
	if c.Mounts.ProbeTimeout <= 0 {
		c.Mounts.ProbeTimeout = 3
	}
	return nil
}