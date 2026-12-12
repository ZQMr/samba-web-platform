-- 003_uploads.sql — 阶段3分片上传 schema
-- uploads 表: 一次上传会话(init 创建, complete 后标 completed, TTL 清理标 expired)
-- upload_chunks 表: 分片元数据(一片一行, hash/大小/到达时间)

CREATE TABLE IF NOT EXISTS uploads (
    id           TEXT PRIMARY KEY,          -- UUID
    share_id     TEXT NOT NULL REFERENCES shares(share_id),
    user_id      TEXT NOT NULL REFERENCES users(id),
    target_path  TEXT NOT NULL,             -- 用户相对路径(resolveWritePath 校验过)
    total_size   INTEGER NOT NULL,          -- 目标文件总大小(bytes)
    chunk_size   INTEGER NOT NULL,          -- 分片大小(bytes)
    chunk_count  INTEGER NOT NULL,          -- 总分片数
    state        TEXT NOT NULL DEFAULT 'uploading', -- uploading | completed | expired | aborted
    created_at   TEXT NOT NULL,
    updated_at   TEXT NOT NULL,             -- 最后一片到达时间(TTL 判活依据)
    completed_at TEXT NOT NULL DEFAULT ''
);
-- 幂等 init: 同用户同共享同目标路径只允许一个活跃上传
CREATE UNIQUE INDEX IF NOT EXISTS idx_uploads_active
    ON uploads(share_id, user_id, target_path) WHERE state = 'uploading';
CREATE INDEX IF NOT EXISTS idx_uploads_state ON uploads(state, updated_at);

CREATE TABLE IF NOT EXISTS upload_chunks (
    upload_id    TEXT NOT NULL REFERENCES uploads(id),
    chunk_index  INTEGER NOT NULL,          -- 0-based
    size         INTEGER NOT NULL,
    sha256       TEXT NOT NULL,
    received_at  TEXT NOT NULL,
    PRIMARY KEY (upload_id, chunk_index)
);
CREATE INDEX IF NOT EXISTS idx_chunks_upload ON upload_chunks(upload_id);