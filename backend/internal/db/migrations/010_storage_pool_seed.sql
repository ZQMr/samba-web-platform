-- 010_storage_pool_seed.sql — 内置测试共享的分组键种子(2026-12-21)
-- testpub/testpriv 在捆绑部署里结构上恒由 swp-samba 容器从同一宿主机目录
-- 提供(compose/entrypoint 固定接线), 底层必然同一存储池; 但两者 CIFS 导出名
-- 不同, 而 CIFS Fsid 是导出级标识(同池不同导出取值不同), 自动派生识别不了
-- 同池 — 不分组时统计条会把同一底层容量计两次。此处播种人工分组键, 让
-- 开源默认部署与升级路径开箱即正确。
-- 铁律: 只填 storage_pool='' 的行(WHERE 条件), 站点人工配置过的键绝不覆盖。
--   .68 生产已人工配 host68-root(testpub/testpriv), 本迁移对其为 no-op。
-- 键值 bundled-samba: 若站点确将两共享移往不同底层盘, 改成两个不同人工键
--   即恢复各自独立计入(分组键是运营配置, 不是硬约束)。

UPDATE shares SET storage_pool = 'bundled-samba'
 WHERE share_id IN ('testpub', 'testpriv') AND storage_pool = '';
