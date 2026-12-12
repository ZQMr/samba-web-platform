# 阶段 1 设计决策记录(DESISIONS)

## A. 上传临时区位置 — 决策: 共享外独立目录 + 同文件系统保证

**决策**: 临时区放在**共享外的独立目录** `/var/lib/sambaweb/uploads/`(容器内 `/app/data/uploads/`), 不放共享目录内。

**理由**:
1. 共享内 `.uploads/` 即使用 `veto files` 隐藏, Samba 侧 `hide dot files` 只影响 SMB 列举, **本地进程和其他协议(NFS/本地)仍可见**, 存在信息泄露面;
2. 共享内临时文件会触发 Samba 侧 inotify/审计噪音;
3. 共享外目录权限完全由 Web 平台控制, 与 Samba 权限模型解耦。

**rename 原子性保证**: 临时区与共享挂载点**必须在同一文件系统**。实现方式:
- 宿主机部署: `/var/lib/sambaweb/uploads` 与 `/mnt/shares` 同盘(同一 ext4/xfs);
- 容器部署: docker volume `shares` 下建 `uploads/` 子目录(与 `/mnt/shares/<share>` 同 volume 同文件系统);
- 启动时校验: `stat -f` 比较临时区与目标共享的 filesystem ID, 不一致则拒绝上传并告警(阶段2实现)。

**Samba 侧配合**(若未来改共享内方案): `veto files = /.uploads/` + `hide dot files = yes` + `delete vetoed = yes`, 三者缺一不可(veto 防列举, hide 防资源管理器显示, delete vetoed 防删除卡死)。

## B. X-Accel-Redirect 契约 — 阶段2下载用, 现在定死

**应用侧**(Go handler, 阶段2实现):
```
GET /api/shares/{share-id}/download?path={rel-path}
  → 鉴权(会话+共享权限+路径校验)通过:
    HTTP/1.1 200 OK
    X-Accel-Redirect: /internal-download/{share-id}/{rel-path}
    X-Accel-Buffering: no
    Content-Type: application/octet-stream
    (空 body)
  → 鉴权失败: 401/403 JSON, 绝不带 X-Accel-Redirect
```

**Nginx 侧**(deploy/nginx/sambaweb.conf 已写):
```
location /internal-download/ {
    internal;                    # 只允许内部跳转
    alias /mnt/shares/;
    add_header Content-Disposition 'attachment';
    sendfile on;
}
```

**关键约束**:
1. `internal` 必须开 — 否则外部可直接拼 URL 绕过鉴权下载;
2. 路径校验在应用层完成(防 `../` 穿越), Nginx 只做物理映射;
3. `X-Accel-Redirect` 的值必须是 Nginx 可识别的 internal location 前缀, 不能是任意路径;
4. 大文件 Range 请求由 Nginx 自动处理(应用层不用管), 但**应用层必须允许 Nginx 的 Range 透传**(不设 `X-Accel-Buffering: yes`)。

## C. 整文件 hash 策略 — 决策: MVP 只做分片级校验, 放弃整文件秒传

**决策**: MVP **不做**前端 Web Worker 流式整文件 SHA-256, 只做分片级 CRC32/SHA-256 校验。

**理由**:
1. **耗时**: 2GB 文件在浏览器 Web Worker 里流式 SHA-256 约需 **8~15 秒**(取决于 CPU, crypto.subtle 比纯 JS 快 3~5 倍但仍可感知), 用户传大文件前要先等 hashing, 体验差;
2. **秒传命中率低**: MVP 阶段共享内容少, 秒传节省的带宽有限, 却引入"hash 碰撞误判秒传"的风险(需服务端二次校验文件大小+首尾块);
3. **分片级校验已够**: 每片 8~16MB, 单片 SHA-256 在 Worker 里 <100ms, 用户无感; 断点续传按片重传, 整文件 hash 非必需;
4. **二期再上**: 若未来需要秒传(如企业网盘去重), 再引入"前端 Worker 整文件 hash + 服务端存在性查询 + 大小/首尾块二次校验"三段式, 且默认关闭、用户可选开启。

**MVP 校验方案**: 每片上传时带 `chunk_sha256`(前端 Worker 计算), 服务端合并后对整文件算一次 SHA-256 存库(用于完整性审计, 不用于秒传)。

## D. multiuser 挂载 — 决策: MVP 不做, 二期启用清单

**决策**: MVP 用**共享凭据挂载**(单一服务账号), 文件级权限由应用层共享级映射判定, **不做** per-user CIFS 挂载。

**二期启用 multiuser 时需要验证的点**:
1. **Samba 侧前提**: `security = ads` 或 `server role = member server` 时 `sec=ntlmssp` + `multiuser` 才稳定; standalone + tdbsam 下 multiuser 行为未充分验证;
2. **cifsidmap**: AD 环境需 `idmap_config` 正确映射 SID→uid/gid, 否则挂载后文件属主显示为 nobody;
3. **uid/gid 映射**: Linux 侧 uid 与 Samba/AD 侧 uid 必须一致或经 idmap 转换, 应用层要以"挂载时指定的 uid"读写, 不能假设与登录用户 uid 相同;
4. **凭据缓存**: `multiuser` 下每用户首次访问需交互认证, Web 平台需预缓存用户凭据(kinit 风格)或改用 `sec=krb5` + keytab;
5. **性能**: per-user 挂载点数量 = 用户数 × 共享数, 100 用户 × 10 共享 = 1000 挂载点, 内核 mount table 压力和 `df` 性能需评估;
6. **回退方案**: multiuser 挂载失败时应用层降级为共享凭据 + 只读, 并告警。

## E. 审计日志防篡改 — 决策: 独立库 + append-only + 只删不改

**决策**:
1. **独立库**: 审计日志写 `audit.db`(与业务库 `sambaweb.db` 物理分离), 业务库损坏/重建/误删不影响审计轨迹;
2. **append-only**: 应用层 `audit.Logger` 只暴露 `Log()`(INSERT) 和 `Purge()`(按保留期 DELETE), **无单条 UPDATE/DELETE 接口**; 想改单条记录只能直接操作数据库(需 DBA 权限, 留痕);
3. **保留策略**: 默认 180 天, `Purge()` 由后台任务每日执行, 只删除 `time < now - retention` 的行;
4. **脱敏**: 密码字段永不记录(代码层无路径); session id 只记前 8 位(`shortID()`); detail 字段经 `sanitize()` 兜底清洗(64 位 hex 截断);
5. **失败不阻断**: 审计写失败只打 slog error, 绝不向业务返回错误(审计是旁路, 不能反压主流程);
6. **二期增强**(可选): 每日审计库导出 + 哈希链(每条记录含前一条 hash), 防 DBA 直接改库; 或转发到外部 SIEM。

## F. 会话固定防护 — 实现细节

**决策**: 登录成功后**销毁旧会话 + 创建新会话**(新 session id), 而非复用旧 id。

**实现**(handler.login):
1. 校验凭据成功;
2. 若请求携带旧 `swp_session` cookie, 先 `Sessions.Logout(oldID)` 销毁;
3. `createSession()` 生成新 32 字节随机 id, 写库, 设新 cookie;
4. 攻击者预植的 cookie 在步骤 2 后失效。

**验证**(阶段1测试用例): 登录前带伪造 cookie → 登录后旧 cookie 访问 `/api/me` 应 401。

## G. 数据库迁移 PostgreSQL 预留

**约束**(已落地在 schema):
- 主键 TEXT(UUID), 不用 INTEGER AUTOINCREMENT;
- 时间 TEXT(ISO8601 UTC), 应用层格式化;
- 布尔 INTEGER 0/1(PG 迁移时改 BOOLEAN);
- 外键显式声明;
- 不用 SQLite 特有函数(`datetime('now')` 仅出现在 migration 记录表, 可替换)。

**迁移步骤**(二期):
1. 加 `postgres` 服务到 compose;
2. `SAMBAWEB_DB_DSN=postgres://...` 指向 PG;
3. `db.Open()` 按 DSN scheme 选 driver(`sqlite3` / `pgx`);
4. migration SQL 用兼容子集(已满足), 个别方言差异用 `-- +migrate Up` 风格分文件处理。
## H. 阶段3上传架构四决策(2026-12-08 定死)

### Q1 临时区位置与合并原子性 — 决策: 共享外本地目录 + copy+rename 两段式落盘

**决策**: 分片数据落容器本地磁盘 `/app/data/uploads/<uploadId>/`(docker volume webdata,
与 A 决策的"共享外独立目录"一致), **不放共享内** — 理由同 A: 防 SMB 侧泄露/inotify 噪音。

**跨文件系统问题(必须正面回答)**: 本地盘 → CIFS 的 rename **不原子也不可行**(EXDEV),
所以合并落盘采用**两段式**:
1. `complete` 时先把全部分片在本地拼成完整临时文件 `merged.bin`(本地 fs 内操作, 快);
2. 然后 **io.Copy 流式写入 CIFS 目标路径的隐藏临时名** `<target>..swp-tmp-<uploadId前8位>`
   (写 CIFS 是流式的, 无原子 rename 需求);
3. 写完后在 **CIFS 同一文件系统内** rename `..swp-tmp-xxx` → 最终名 — **这一步是同 fs rename,
   原子**, 用户要么看到旧文件要么看到新文件, 永远看不到半成品。

**A 决策"同文件系统校验"的落地**: 校验点从"临时区 vs 共享挂载点"(A 原文场景是共享内临时区,
已废弃)转为"**合并临时文件 vs 最终目标必须在同一 fs**"。代码(`uploadservicice` complete 路径):

```go
// sameFS 校验: 合并临时文件与最终目标必须同文件系统(rename 原子性前提)。
// 本实现中合并临时文件写在目标同目录(CIFS 上), 天然同 fs; 校验是防配置错误
// (如目标路径被手工指到别的挂载点)的兜底, statfs 比较 device id。
func sameFS(p1, p2 string) (bool, error) {
    var s1, s2 unix.Statfs_t
    if err := unix.Statfs(p1, &s1); err != nil { return false, err }
    if err := unix.Statfs(p2, &s2); err != nil { return false, err }
    return s1.Dev == s2.Dev, nil
}
```

**注意**: 拼接后的 merged.bin 直接放 CIFS 目标同目录(而不是本地盘), 这样"写临时文件+rename"
全程在 CIFS 内完成, 原子性最好; 本地盘只做分片暂存。分片→merged 的拼接是流式 io.Copy,
2GB 文件峰值内存恒定(32KB buffer), 磁盘峰值 = 分片区 + merged 区 ≈ 2× 文件大小,
容器盘 7.6GB 可用 → **单上传上限设 3GB**(init 时校验 totalSize, 超了 400)。

### Q2 合并/落盘策略 — 决策: 分片顺序 io.Copy 拼接 + CIFS 内隐藏临时名 + 同 fs rename

**不选 pwrite 预分配**(CIFS 上随机写性能差且 SMB 协议要模拟, 复杂度不值), **不选 cat 子进程**
(容器内无 cat 保证, Go 原生 io.Copy 更可控)。

**流程**(complete, 幂等):
1. 校验全部分片到齐(status 接口同源判定);
2. 在目标目录创建 `<name>..swp-tmp-<uid8>` (CIFS 内), 按 index 顺序 io.Copy 各分片写入;
3. 每片写入后校验该片 SHA-256(Q4), 不匹配 → 删临时文件, 返回 409 chunk checksum mismatch;
4. 全部写完 → 同 fs rename 到最终名(目标已存在 → 409 conflict, 不静默覆盖, 与 2b rename 语义一致);
5. rename 成功 → 删分片目录, 元数据标 completed。

**半成品可见性**: 隐藏临时名 `..swp-tmp-` 前缀 + 浏览 API 过滤(见 Q2 末), 用户永远看不到
未完成文件。**浏览过滤**: ListDir 跳过 name 以 `..swp-tmp-` 开头的条目(与 Samba veto files
`/.uploads/` 双保险, 但主过滤在应用层)。

**上传中目标路径不可下载/覆盖**: init 时在 DB 登记 (shareID, targetPath) → uploadId 映射
(state=uploading); download/mkdir/rename/delete 遇到"目标路径有活跃上传"一律 409
(upload in progress)。complete 后映射删除。

### Q3 分片大小与 Nginx — 决策: 分片 8MB, client_max_body_size 12m

**分片 8MB** 理由:
- 断点续传粒度与重传成本的折中: 8MB 在局域网 CIFS ~1s 传完, 重传浪费可忽略;
- 2GB 文件 = 256 片, 元数据量可控(SQLite 一行一片, 256 行无压力);
- 太小(1MB)→ 2GB 要 2048 片, init/status 元数据膨胀; 太大(32MB)→ 弱网重传成本高。

**Nginx client_max_body_size 12m** 理由: 必须 ≥ 分片大小 + HTTP 头/multipart 边界余量。
8MB 分片 + base64/编码膨胀无(二进制直传), 12m 留 50% 余量防未来分片调大到 10MB 时
忘改 Nginx 就 413。**两者匹配关系写进配置注释**, 改分片大小必须同步改 Nginx。
Go 侧 http.MaxBytesReader 同样设 12MB 双保险。

### Q4 整文件 hash — 决策: 沿用 C, 只做分片级 SHA-256, 不做秒传

**沿用 A/C 决策不改主意**。分片 hash 方案:
- **前端**: 每片上传前在 Web Worker 用 crypto.subtle.digest('SHA-256') 算片 hash,
  PUT 时带 `X-Chunk-Sha256` 头(8MB 片 Worker 内 <100ms, 用户无感);
- **后端**: 收片后对流式写入的数据同步算 SHA-256(io.Copy 包一层 hash.Writer),
  与头比对, 不匹配 → 409 且**该片不落盘**(前端重传该片);
- **complete 时**: 对 merged 全文件再算一次 SHA-256 存 DB(完整性审计用, 不用于秒传);
- **校验失败重传**: 前端收到 409 checksum mismatch → 自动重传该片(最多 3 次),
  仍失败 → 标记该片失败, 用户可手动重试;
- **断点续传**: status 接口返回缺失片列表, 前端只补缺失片, 已收片不重传。

**幂等保证**(四接口):
- init: (shareID, userID, targetPath) 唯一索引; 重复 init 同参数 → 返回已有 uploadId(200);
  同路径不同参数(大小/片数变了)→ 409 conflict(必须显式 abort 旧的再 init);
- chunk PUT: 分片表 (uploadId, index) 唯一; 重复传同片 → 覆盖写+返回 200(不重复计,
  received 计数按 DISTINCT index);
- complete: 状态机 uploading→completed 单向; 重复 complete → 200 返回同一结果(幂等),
  不重复合并;
- 并发 init 同路径: DB 唯一索引兜底, 后到的拿到 409 或已有 uploadId(实现用
  INSERT OR IGNORE + 回查, 无竞态)。
