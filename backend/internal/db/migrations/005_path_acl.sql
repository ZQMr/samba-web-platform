-- 005_path_acl.sql — 目录级路径 ACL(2026-12-11)
-- role_share_access 增加 allowed_path 列:
--   '/'            = 整盘(默认, 与旧行为完全一致)
--   '/DJI-Action4' = 仅限该目录及其子树(写入时归一化, 见 service 层 NormalizeACLPath)
-- fail-closed: 解析权限时空/非法值一律按"无权限"处理(service 层强制),
-- 本列 DEFAULT '/' 只保证老行升级后语义不变。
ALTER TABLE role_share_access ADD COLUMN allowed_path TEXT NOT NULL DEFAULT '/';