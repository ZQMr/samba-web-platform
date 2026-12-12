-- 004_rbac.sql — RBAC 多用户多角色 schema(2026-12-11)
-- 设计: User → UserRole → Role → RoleShareAccess → Share
--   * admin 是保留角色名(is_builtin=1): 不可删除、不可改名、不可降级;
--     持有 admin 角色的用户 = 超级管理员(管理接口唯一放行依据)。
--   * user_share_access(旧的用户级授权表)保留但废弃: 权限解析只走角色链,
--     fail-closed — 用户没有任何角色或角色没有任何共享授权时, 一律拒绝。
--   * 兼容性约定与 001 一致: TEXT 主键(UUID)、TEXT 时间(ISO8601 UTC)、
--     INTEGER 布尔(0/1), 可平迁 PostgreSQL。

CREATE TABLE IF NOT EXISTS roles (
    id          TEXT PRIMARY KEY,
    name        TEXT NOT NULL UNIQUE,
    display_name TEXT NOT NULL DEFAULT '',
    description TEXT NOT NULL DEFAULT '',
    is_builtin  INTEGER NOT NULL DEFAULT 0,  -- 1=admin 保留角色, 禁删/禁改名/禁降级
    created_at  TEXT NOT NULL,
    updated_at  TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS role_share_access (
    role_id    TEXT NOT NULL REFERENCES roles(id),
    share_id   TEXT NOT NULL REFERENCES shares(share_id),
    can_read   INTEGER NOT NULL DEFAULT 0,
    can_write  INTEGER NOT NULL DEFAULT 0,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (role_id, share_id)
);
CREATE INDEX IF NOT EXISTS idx_rsa_role ON role_share_access(role_id);
CREATE INDEX IF NOT EXISTS idx_rsa_share ON role_share_access(share_id);

CREATE TABLE IF NOT EXISTS user_roles (
    user_id    TEXT NOT NULL REFERENCES users(id),
    role_id    TEXT NOT NULL REFERENCES roles(id),
    granted_at TEXT NOT NULL,
    PRIMARY KEY (user_id, role_id)
);
CREATE INDEX IF NOT EXISTS idx_ur_user ON user_roles(user_id);
CREATE INDEX IF NOT EXISTS idx_ur_role ON user_roles(role_id);

-- 默认密码强制修改(2026-12-11): initdb 创建的账号 must_change_password=1,
-- 首次登录必须改密才能继续用(前端强制弹窗 + 后端 /api/auth/change-password)。
-- ALTER 加列: SQLite 支持; 老库升级安全(带 DEFAULT)。
ALTER TABLE users ADD COLUMN must_change_password INTEGER NOT NULL DEFAULT 0;