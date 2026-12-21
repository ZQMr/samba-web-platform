-- 011_upload_overwrite.sql 显式覆盖上传(2026-12-21, 老大拍板): uploads.overwrite 标志列。
-- overwrite=1 且目标已存在 → 合并阶段以同目录 tmp + rename 原子替换旧文件
-- (审计 detail 标注 overwrite=1 与 old_size 留取证线索);
-- overwrite=0(默认)行为不变: 目标存在 → merge_failed "target already exists";
-- 目录目标永不覆盖(与无标志同样拒绝)。
ALTER TABLE uploads ADD COLUMN overwrite INTEGER NOT NULL DEFAULT 0;
