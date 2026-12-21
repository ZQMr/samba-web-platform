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
	// StoragePool 存储池人工分组键(009 迁移, 2026-12-21): 同键共享视为位于
	// 同一底层存储池, 前端统计条按池去重后容量只计一次。
	// 空 = 未人工分组(后端以 statfs Fsid 派生设备级/导出级标识兜底;
	// 同池不同导出必须配人工键 — 详见 operator.poolKeyFor 注释)。
	StoragePool string    `json:"storage_pool,omitempty"`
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
	// PoolKey 底层存储池标识(2026-12-21 容量去重): 同一底层池/文件系统的多个
	// 共享取到同一键, 前端统计条据此只计一次。空串 = 无法可靠区分(各自独立计)。
	// 解析优先级见 operator.poolKeyFor。纯附加字段, 不改三个容量字段语义。
	PoolKey string `json:"pool_key,omitempty"`
}

// ShareView 共享列表 API 返回视图(元数据+实时探测状态)。
type ShareView struct {
	ShareID     string     `json:"share_id"`
	Name        string     `json:"name"`
	MountPoint  string     `json:"mount_point"`
	ReadOnly    bool       `json:"read_only"`
	Online      bool       `json:"online"` // statfs 探测结果
	CanWrite    bool       `json:"can_write"`
	// StoragePool 人工分组键透传(统计条主要消费 disk_usage.pool_key,
	// 此字段仅供运维核对分组配置; 空时 JSON 省略)。
	StoragePool string     `json:"storage_pool,omitempty"`
	DiskUsage   *DiskUsage `json:"disk_usage,omitempty"`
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