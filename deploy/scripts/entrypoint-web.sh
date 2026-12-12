#!/bin/sh
# entrypoint-web.sh — web 容器入口: 先挂载 Samba 共享, 再启动服务。
# 挂载失败不阻断启动(共享列表会显示离线, readyz 会 503),
# 但每个挂载点重试 3 次(间隔 2s), 容忍 samba 容器慢启动。
set -e

MOUNT_BASE="${SAMBAWEB_MOUNT_BASE:-/mnt/shares}"
SAMBA_SERVER="${SAMBA_SERVER:-samba}"
CRED_FILE="${SAMBA_CRED_FILE:-/run/secrets/samba-credentials}"
REAL_CRED_FILE="${SAMBA_REAL_CRED_FILE:-/run/secrets/samba-real-credentials}"
REAL_SERVER="${SAMBA_REAL_SERVER:-}"
MOUNT_SCRIPT="/app/mount-shares.sh"

# 测试共享(从 samba 容器)
SHARES="testpub testpriv"
# 真实共享(外部 NAS/Samba 服务器), 格式: "localname:remotename"
REAL_SHARES="${SAMBA_REAL_SHARES:-}"

mkdir -p "$MOUNT_BASE"

# mount_one <local_name> <remote_name> <server> <cred_file>
mount_one() {
    local lname="$1"
    local rname="$2"
    local server="$3"
    local cred="$4"
    local mp="$MOUNT_BASE/$lname"
    local attempt=1 max=3
    local server_ip
    server_ip=$(getent hosts "$server" 2>/dev/null | awk '{print $1; exit}')
    if [ -z "$server_ip" ]; then
        server_ip="$server"
        echo "[entrypoint] WARN: cannot resolve $server, fallback to hostname"
    fi
    while [ $attempt -le $max ]; do
        echo "[entrypoint] mounting //$server_ip/$rname -> $mp (attempt $attempt/$max)"
        if sh "$MOUNT_SCRIPT" "$server_ip" "$rname" "$mp" "$cred"; then
            echo "[entrypoint] mount OK: $lname"
            return 0
        fi
        attempt=$((attempt + 1))
        sleep 2
    done
    echo "[entrypoint] WARN: mount FAILED for $lname (继续启动, readyz 会报离线)"
    return 1
}

# 挂载测试共享(local=remote)
for share in $SHARES; do
    mount_one "$share" "$share" "$SAMBA_SERVER" "$CRED_FILE" || true
done

# 挂载真实共享
if [ -n "$REAL_SHARES" ] && [ -n "$REAL_SERVER" ]; then
    for pair in $REAL_SHARES; do
        lname="${pair%%:*}"
        rname="${pair##*:}"
        mount_one "$lname" "$rname" "$REAL_SERVER" "$REAL_CRED_FILE" || true
    done
fi

# 挂载 NAS2 共享(第二台外部 NAS, 独立服务器+独立凭据; SAMBA_NAS2_* 留空则跳过)
NAS2_SERVER="${SAMBA_NAS2_SERVER:-}"
NAS2_SHARES="${SAMBA_NAS2_SHARES:-}"
NAS2_CRED_FILE="${SAMBA_NAS2_CRED_FILE:-}"
if [ -n "$NAS2_SHARES" ] && [ -n "$NAS2_SERVER" ]; then
    for pair in $NAS2_SHARES; do
        lname="${pair%%:*}"
        rname="${pair##*:}"
        mount_one "$lname" "$rname" "$NAS2_SERVER" "$NAS2_CRED_FILE" || true
    done
fi

echo "[entrypoint] mounts done, starting server..."
exec /app/server -config /app/config.yaml
