-- 001_init.sql — 独立审计库 schema
-- 独立于业务库: 业务库损坏/重建不影响审计轨迹;
-- 应用层对该库只 INSERT + SELECT, 不提供 UPDATE/DELETE 接口(防篡改, 见 docs/DESISIONS.md E)。
-- 保留策略: 后台任务按 retention_days 删除过期行(唯一的 DELETE 路径, 只删不改)。

CREATE TABLE IF NOT EXISTS audit_logs (
    id       INTEGER PRIMARY KEY,
    time     TEXT NOT NULL,
    user_id  TEXT NOT NULL DEFAULT '',
    username TEXT NOT NULL DEFAULT '',
    action   TEXT NOT NULL,
    resource TEXT NOT NULL DEFAULT '',
    detail   TEXT NOT NULL DEFAULT '',
    ip       TEXT NOT NULL DEFAULT '',
    success  INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_audit_time ON audit_logs(time);
CREATE INDEX IF NOT EXISTS idx_audit_user ON audit_logs(username, time);