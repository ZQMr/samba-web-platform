// Package model — RBAC 模型(2026-12-11 新增)。
package model

import "time"

// Role 平台角色。name 是权限解析的稳定标识("admin" 为保留超级管理员角色);
// IsBuiltin 标记保留角色: 不可删除、不可改名、不可从用户身上降级移除。
type Role struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	DisplayName string    `json:"display_name"`
	Description string    `json:"description"`
	IsBuiltin   bool      `json:"is_builtin"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// RoleShareAccess 角色→共享读写授权(RBAC 权限链的最后一环)。
// AllowedPath 目录级 ACL(2026-12-11): "/"=整盘; "/DJI-Action4"=仅限该目录及子树。
// 空字符串按 "/" 处理(fail-safe 归一化, 见 fsafe.NormalizeACLPath)。
type RoleShareAccess struct {
	RoleID      string    `json:"role_id"`
	ShareID     string    `json:"share_id"`
	CanRead     bool      `json:"can_read"`
	CanWrite    bool      `json:"can_write"`
	AllowedPath string    `json:"allowed_path"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// UserRole 用户→角色绑定(多对多)。
type UserRole struct {
	UserID    string    `json:"user_id"`
	RoleID    string    `json:"role_id"`
	GrantedAt time.Time `json:"granted_at"`
}

// AdminRoleName 是保留的超级管理员角色名(代码级常量, initdb/回归脚本共用)。
const AdminRoleName = "admin"