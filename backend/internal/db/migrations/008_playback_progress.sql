-- 008_playback_progress.sql — 网页播放进度记忆/断点续播(2026-12-16)
-- playback_progress 表: 网页端 <video>/<audio> 播放位置, 按用户隔离。
-- 只记录网页播放进度; 不参与上传/回收站/移动复制核心逻辑; 本地播放 M3U 不追踪。
-- file_path 存共享内规范化相对路径(无首斜杠, 与 trash/transfer 的路径约定一致)。
-- 兼容性约定与 001 一致: TEXT 主键/外键、TEXT 时间(ISO8601 UTC)。

CREATE TABLE IF NOT EXISTS playback_progress (
    user_id      TEXT NOT NULL REFERENCES users(id),
    share_id     TEXT NOT NULL,
    file_path    TEXT NOT NULL,             -- 共享内规范化相对路径(无首斜杠)
    position_sec REAL NOT NULL DEFAULT 0,   -- 上次播放位置(秒)
    duration_sec REAL NOT NULL DEFAULT 0,   -- 媒体总时长(秒, 前端 loadedmetadata 时已知)
    updated_at   TEXT NOT NULL,
    PRIMARY KEY(user_id, share_id, file_path)
);
-- 按用户清理/查询(删除用户、按用户列出进度)
CREATE INDEX IF NOT EXISTS idx_progress_user ON playback_progress(user_id);
-- 运维: 找出长期未更新的陈旧进度行(清理用)
CREATE INDEX IF NOT EXISTS idx_progress_updated ON playback_progress(updated_at);
