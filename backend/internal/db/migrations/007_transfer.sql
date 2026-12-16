-- 007_transfer.sql — 跨目录/跨共享移动与复制(2026-12-16)
-- transfer_tasks 表: 复制/跨共享移动的后台任务状态机(同共享 rename 走同步, 不落表)。
-- 状态: running | completed | failed(单向迁移, 终态不可逆; 并发占坑靠条件更新)。
-- 兼容性约定与 001 一致: TEXT 主键(UUID)、TEXT 时间(ISO8601 UTC)、INTEGER 布尔(0/1)。

CREATE TABLE IF NOT EXISTS transfer_tasks (
    id            TEXT PRIMARY KEY,          -- UUID
    user_id       TEXT NOT NULL REFERENCES users(id),
    mode          TEXT NOT NULL,             -- copy | move
    src_share_id  TEXT NOT NULL,
    src_path      TEXT NOT NULL,             -- 共享内相对路径(源)
    dst_share_id  TEXT NOT NULL,
    dst_path      TEXT NOT NULL,             -- 目标父目录(共享内相对路径; ""=目标共享根)
    name          TEXT NOT NULL,             -- 落位文件名(= 源 basename)
    is_dir        INTEGER NOT NULL DEFAULT 0,
    state         TEXT NOT NULL DEFAULT 'running', -- running | completed | failed
    bytes_done    INTEGER NOT NULL DEFAULT 0, -- 已传输字节数(进度)
    bytes_total   INTEGER NOT NULL DEFAULT 0, -- 预估总字节数(进度分母)
    entries_done  INTEGER NOT NULL DEFAULT 0, -- 已完成文件数(目录递归进度)
    entries_total INTEGER NOT NULL DEFAULT 0, -- 预估文件总数
    error         TEXT NOT NULL DEFAULT '',  -- 失败原因(成功为空)
    created_at    TEXT NOT NULL,
    updated_at    TEXT NOT NULL,
    finished_at   TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_transfer_user ON transfer_tasks(user_id, created_at);
CREATE INDEX IF NOT EXISTS idx_transfer_state ON transfer_tasks(state, updated_at);
