// Package model 定义领域模型。
// 设计约束: 所有模型使用可迁移到 PostgreSQL 的类型(时间统一 time.Time,
// ID 用字符串 UUID, 不用 SQLite 特有的 ROWID 语义)。
package model

import "time"

// User 平台用户。password_hash 仅 LocalProvider 使用;
// Samba/LDAP 用户该字段为空, auth_source 标记来源。
type User struct {
	ID           string    `json:"id"`
	Username     string    `json:"username"`
	DisplayName  string    `json:"display_name"`
	PasswordHash string    `json:"-"` // 永不序列化到 JSON
	AuthSource   string    `json:"auth_source"` // local | samba | ldap
	Status       string    `json:"status"`      // active | disabled
	// MustChangePassword 默认密码强制修改标记(initdb 创建的账号=1)。
	// 为 1 时后端只放行登录/改密/登出接口, 其他一律 403(前端引导改密)。
	MustChangePassword bool `json:"must_change_password"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// Session 服务端会话。ID 为密码学随机 32 字节 hex;
// 登录成功后必须重新生成(防会话固定)。
type Session struct {
	ID         string    `json:"-"`
	UserID     string    `json:"user_id"`
	Username   string    `json:"username"`
	CreatedAt  time.Time `json:"created_at"`
	ExpiresAt  time.Time `json:"expires_at"`
	IP         string    `json:"ip"`
	UserAgent  string    `json:"user_agent"`
}

// Share 共享元数据 + 挂载点映射。
// ShareID 是逻辑 ID(如 "docs"), MountPoint 是挂载后的本地路径
// (<mount_base>/<share_id>), 二者解耦: 挂载点可由 operator 重建。
type Share struct {
	ShareID     string    `json:"share_id"`
	Name        string    `json:"name"`        // 展示名
	SambaShare  string    `json:"samba_share"` // SMB 协议侧共享名
	MountPoint  string    `json:"mount_point"` // 本地挂载路径
	ReadOnly    bool      `json:"read_only"`
	Description string    `json:"description"`
	Status      string    `json:"status"` // active | inactive (配置态, 非探测态)
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// ShareAccess 用户→共享访问映射(只读缓存, 从 Samba 侧同步, MVP 手工维护)。
// 权限粒度: 共享级。CanWrite 决定阶段 2 上传/删除是否放行。
type ShareAccess struct {
	UserID    string `json:"user_id"`
	ShareID   string `json:"share_id"`
	CanRead   bool   `json:"can_read"`
	CanWrite  bool   `json:"can_write"`
	SyncedAt  time.Time `json:"synced_at"`
}

// DiskUsage 挂载点容量(statfs 采集)。挂载离线/探测失败时为 nil(JSON 省略)。
type DiskUsage struct {
	TotalBytes int64 `json:"total_bytes"`
	UsedBytes  int64 `json:"used_bytes"`
	FreeBytes  int64 `json:"free_bytes"`
}

// ShareView 共享列表 API 返回视图(元数据+实时探测状态)。
type ShareView struct {
	ShareID    string      `json:"share_id"`
	Name       string      `json:"name"`
	MountPoint string      `json:"mount_point"`
	ReadOnly   bool        `json:"read_only"`
	Online     bool        `json:"online"` // statfs 探测结果
	CanWrite   bool        `json:"can_write"`
	DiskUsage  *DiskUsage  `json:"disk_usage,omitempty"`
}

// AuditEvent 审计事件。写入独立审计库, append-only。
type AuditEvent struct {
	ID        int64     `json:"id"`
	Time      time.Time `json:"time"`
	UserID    string    `json:"user_id"`
	Username  string    `json:"username"`
	Action    string    `json:"action"` // login_success | login_failed | share_list | ...
	Resource  string    `json:"resource"`
	Detail    string    `json:"detail"` // 已脱敏
	IP        string    `json:"ip"`
	Success   bool      `json:"success"`
}