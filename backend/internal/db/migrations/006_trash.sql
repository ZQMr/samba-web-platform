-- 006_trash.sql — 跨平台回收站(Soft Delete, 2026-12-12)
-- 删除语义变更: DELETE 不再物理抹除, 而是 os.Rename 到共享根下隐藏目录 .trash/
-- (同一 CIFS 挂载点内原子重命名, 0 拷贝), DB 记录原路径供恢复。
-- 兼容性约定与 001 一致: TEXT 主键(UUID)、TEXT 时间(ISO8601 UTC)、INTEGER 布尔(0/1)。

CREATE TABLE IF NOT EXISTS trash_items (
    id                 TEXT PRIMARY KEY,
    share_id           TEXT NOT NULL REFERENCES shares(share_id),
    original_path      TEXT NOT NULL,             -- 删除前的共享内相对路径
    trash_rel          TEXT NOT NULL,             -- .trash/ 内的相对名(rename 目标)
    deleted_by_user_id TEXT NOT NULL REFERENCES users(id),
    deleted_at         TEXT NOT NULL,             -- ISO8601 UTC
    size               INTEGER NOT NULL DEFAULT 0, -- 文件字节数; 目录记 0
    is_dir             INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_trash_user ON trash_items(deleted_by_user_id);
CREATE INDEX IF NOT EXISTS idx_trash_share ON trash_items(share_id);
CREATE INDEX IF NOT EXISTS idx_trash_deleted_at ON trash_items(deleted_at);