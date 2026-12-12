-- 001_init.sql — 业务库初始 schema
-- 兼容性约定(保证可迁移 PostgreSQL):
--   * 主键一律 TEXT(UUID), 不用 INTEGER AUTOINCREMENT
--   * 时间一律 TEXT(ISO8601 UTC), 由应用层格式化, 不用 DATETIME 默认值
--   * 布尔用 INTEGER 0/1 (PG 迁移时改 BOOLEAN)
--   * 外键显式声明, 不依赖 SQLite 隐式行为

CREATE TABLE IF NOT EXISTS users (
    id            TEXT PRIMARY KEY,
    username      TEXT NOT NULL UNIQUE,
    display_name  TEXT NOT NULL DEFAULT '',
    password_hash TEXT NOT NULL DEFAULT '',
    auth_source   TEXT NOT NULL DEFAULT 'local',
    status        TEXT NOT NULL DEFAULT 'active',
    created_at    TEXT NOT NULL,
    updated_at    TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS sessions (
    id         TEXT PRIMARY KEY,
    user_id    TEXT NOT NULL REFERENCES users(id),
    ip         TEXT NOT NULL DEFAULT '',
    user_agent TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    expires_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_sessions_user ON sessions(user_id);
CREATE INDEX IF NOT EXISTS idx_sessions_expires ON sessions(expires_at);

CREATE TABLE IF NOT EXISTS shares (
    share_id    TEXT PRIMARY KEY,
    name        TEXT NOT NULL,
    samba_share TEXT NOT NULL,
    mount_point TEXT NOT NULL,
    read_only   INTEGER NOT NULL DEFAULT 0,
    description TEXT NOT NULL DEFAULT '',
    status      TEXT NOT NULL DEFAULT 'active',
    created_at  TEXT NOT NULL,
    updated_at  TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS user_share_access (
    user_id   TEXT NOT NULL REFERENCES users(id),
    share_id  TEXT NOT NULL REFERENCES shares(share_id),
    can_read  INTEGER NOT NULL DEFAULT 1,
    can_write INTEGER NOT NULL DEFAULT 0,
    synced_at TEXT NOT NULL,
    PRIMARY KEY (user_id, share_id)
);
CREATE INDEX IF NOT EXISTS idx_usa_user ON user_share_access(user_id);

-- audit_logs 在独立审计库中(audit.db), 不在业务库内 — 见 docs/DESISIONS.md E 节。