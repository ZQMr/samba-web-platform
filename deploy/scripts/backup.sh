#!/bin/bash
# backup.sh — Samba Web 平台数据库定时备份(宿主机运行)
#
# 背景: sambaweb.db 跑在 SQLite WAL 模式, 直接 cp/rsync 拷 db 文件会读到
#       不一致快照(WAL 里未 checkpoint 的写丢失, 或拷到半写状态损坏库)。
#
# 方案(2026-12-09 实测定稿):
#   sqlite3 的 .backup 命令**不能直接写到 CIFS/NAS 挂载点** —— 实测(空库也复现)
#   .backup 到 CIFS 目标必报 "database is locked"(strace 实锤: 对目标文件的
#   fcntl F_WRLCK 在 CIFS 上返回 EACCES, sqlite 判锁失败)。本地盘目标正常。
#   因此采用两段式:
#     1. sqlite3 .backup 到本地暂存目录(本地盘, WAL 安全的一致快照)
#     2. PRAGMA integrity_check 校验暂存文件
#     3. cp 到 NAS 备份目录(.part 临时名), 复核完整性后 mv 成正式名
#     4. 任一环节失败即退出非零, 绝不留下半截备份
#
# 源 DB  : /var/lib/docker/volumes/deploy_webdata/_data/sambaweb.db (docker volume)
# 暂存   : /var/tmp/sambaweb-backup-staging/ (本地盘, 用后即删)
# 目标   : /mnt/sambaweb-shares/backup-hdd/DB_Backups/  (NAS .35 Backup-HDD)
# 保留   : 14 天, 超期自动清理
# 日志   : /var/log/sambaweb-backup.log
#
# 用法: bash backup.sh   (cron: 0 3 * * *)

set -euo pipefail

# ---------- 配置 ----------
DB_SRC="/var/lib/docker/volumes/deploy_webdata/_data/sambaweb.db"
NAS_MOUNT="/mnt/sambaweb-shares/backup-hdd"
BACKUP_DIR="${NAS_MOUNT}/DB_Backups"
STAGING_DIR="/var/tmp/sambaweb-backup-staging"
RETENTION_DAYS=14
LOG_FILE="/var/log/sambaweb-backup.log"
STAMP="$(date +%F)"
BACKUP_FILE="${BACKUP_DIR}/sambaweb_${STAMP}.db"
STAGING_FILE="${STAGING_DIR}/sambaweb_${STAMP}.db"

# ---------- 日志 ----------
log() {
    echo "[$(date '+%F %T')] $*" | tee -a "$LOG_FILE"
}

# ---------- 清理函数: 退出时清掉暂存与 .part 残留 ----------
cleanup() {
    rm -f "$STAGING_FILE" "${BACKUP_FILE}.part" "${BACKUP_FILE}.part-shm" "${BACKUP_FILE}.part-wal" 2>/dev/null || true
}
trap cleanup EXIT

log "===== backup start ====="

# ---------- 前置检查 ----------
if [ ! -f "$DB_SRC" ]; then
    log "ERROR: 源 DB 不存在: $DB_SRC"
    exit 1
fi

# NAS 挂载点必须在线。离线时拒绝备份, 绝不退化到本地盘(本地盘备份等于没备份)。
# 用 timeout 保护: CIFS 僵死挂载上 stat/mountpoint 可能 hang 在内核态。
if ! timeout 5 mountpoint -q "$NAS_MOUNT" 2>/dev/null; then
    log "ERROR: NAS 挂载点离线或僵死: $NAS_MOUNT — 拒绝备份(不落本地盘)"
    exit 1
fi

mkdir -p "$BACKUP_DIR" "$STAGING_DIR"
log "目标目录就绪: $BACKUP_DIR"

# ---------- 第 1 步: sqlite3 原生 .backup 到本地暂存(WAL 安全) ----------
rm -f "$STAGING_FILE"
if ! sqlite3 "$DB_SRC" ".backup '${STAGING_FILE}'" 2>>"$LOG_FILE"; then
    log "ERROR: sqlite3 .backup 到暂存目录失败"
    exit 1
fi

# ---------- 第 2 步: 暂存文件完整性自检 ----------
INTEG="$(sqlite3 "$STAGING_FILE" "PRAGMA integrity_check;" 2>>"$LOG_FILE")"
if [ "$INTEG" != "ok" ]; then
    log "ERROR: 暂存备份完整性检查失败: $INTEG"
    exit 1
fi
log "暂存备份完整性检查: ok"

# ---------- 第 3 步: 拷贝到 NAS + 复核 ----------
# 先写 .part 再 mv, 避免 NAS 上出现半截文件被当成有效备份
PART_FILE="${BACKUP_FILE}.part"
rm -f "$PART_FILE" "${PART_FILE}-shm" "${PART_FILE}-wal"
if ! cp -f "$STAGING_FILE" "$PART_FILE" 2>>"$LOG_FILE"; then
    log "ERROR: 拷贝到 NAS 失败: $PART_FILE"
    exit 1
fi

# NAS 副本复核: 文件必须能过 integrity_check(防 CIFS 写入截断/损坏)。
# 注意: sqlite3 打开 .part 文件会在旁边生成 -shm/-wal, 复核完必须清掉,
# 否则残留文件会被误当成备份(12-09 实测踩到)。
NAS_INTEG="$(timeout 30 sqlite3 "$PART_FILE" "PRAGMA integrity_check;" 2>>"$LOG_FILE" || echo TIMEOUT_OR_FAIL)"
if [ "$NAS_INTEG" != "ok" ]; then
    log "ERROR: NAS 副本完整性检查失败: $NAS_INTEG"
    rm -f "$PART_FILE" "${PART_FILE}-shm" "${PART_FILE}-wal"
    exit 1
fi

# mv 前清掉 sqlite3 复核时生成的 -shm/-wal(否则 mv 后残留文件会被误当成备份)
rm -f "${PART_FILE}-shm" "${PART_FILE}-wal"
mv -f "$PART_FILE" "$BACKUP_FILE"
SIZE="$(du -h "$BACKUP_FILE" | cut -f1)"
log "备份完成: $BACKUP_FILE ($SIZE), NAS 副本完整性检查: ok"

# ---------- 第 4 步: 保留策略 — 清理超过 RETENTION_DAYS 天的旧备份 ----------
DELETED="$(find "$BACKUP_DIR" -maxdepth 1 -name 'sambaweb_*.db' -mtime +"$RETENTION_DAYS" -print -delete 2>/dev/null | wc -l)"
log "清理: 删除 $DELETED 个超过 ${RETENTION_DAYS} 天的旧备份"

# ---------- 收尾统计 ----------
TOTAL="$(find "$BACKUP_DIR" -maxdepth 1 -name 'sambaweb_*.db' | wc -l)"
log "当前备份总数: $TOTAL"
log "===== backup end ====="