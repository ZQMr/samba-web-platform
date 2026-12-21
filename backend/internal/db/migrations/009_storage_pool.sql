-- 009_storage_pool.sql — 容量统计的存储池分组键(2026-12-21)
-- shares.storage_pool: 可选的人工分组键。同键的共享视为位于同一底层存储池/
-- 同一文件系统, 前端统计条按池去重后容量只计一次(修复同池多共享重复累计)。
-- 空串 = 未人工分组: 后端对非 CIFS 挂载自动用 statfs Fsid 派生标识;
-- CIFS 的 Fsid 是按连接/导出派生的值, 不能标识底层池(2026-12-21 实测:
-- 同一池的三个导出 statfs 容量逐字节一致但 Fsid 互不相同), 故 CIFS 共享
-- 未配人工键时各自独立计入(等同旧行为, 绝不按容量数字猜测去重)。
-- 兼容性约定与 001 一致: TEXT NOT NULL DEFAULT '', 不加索引(列表全表仅个位数行)。

ALTER TABLE shares ADD COLUMN storage_pool TEXT NOT NULL DEFAULT '';
