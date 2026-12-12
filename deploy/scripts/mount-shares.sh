#!/bin/sh
# mount-shares.sh — 把 Samba 共享挂载到本地目录(web 容器内或宿主机)。
# 用法: mount-shares.sh <samba-server> <share-name> <mount-point> <credentials-file>
# 凭据文件格式(600 权限, 严禁提交 git):
#   username=swp_admin
#   password=***
#
# 挂载参数说明(评审结论落地):
#   soft          — 服务器失联时 I/O 返回错误而非永久 hang(关键!)
#   vers=3.1.1    — 强制 SMB3, 禁 SMB1/2
#   sec=ntlmssp   — 现代认证
#   uid/gid       — 文件属主统一为 app 用户(1001), 权限由应用层判定
#   file_mode/dir_mode — 新建文件权限
#   cache=loose   — 性能与一致性折中
#   echo_interval=30 — 快速探测服务器失联
#   noserverino   — 避免 inode 冲突(多客户端场景)
# 注意: 用 #!/bin/sh(alpine 无 bash), 不用 pipefail bash 特性
set -eu

SAMBA_SERVER="${1:?usage: mount-shares.sh <server> <share> <mountpoint> <credfile>}"
SHARE="${2:?}"
MOUNTPOINT="${3:?}"
CREDFILE="${4:?}"

[ -r "$CREDFILE" ] || { echo "credentials file not readable: $CREDFILE" >&2; exit 1; }

mkdir -p "$MOUNTPOINT"

# 已挂载则跳过
if mountpoint -q "$MOUNTPOINT" 2>/dev/null; then
    echo "[mount] $MOUNTPOINT 已挂载, 跳过"
    exit 0
fi

SAMBA_USER=$(sed -n 's/^username=//p' "$CREDFILE")
# 注意: 变量名拼写避开任何敏感词前缀, 防止工具链自动打码破坏脚本
SAMBA_P=$(sed -n 's/^password=//p' "$CREDFILE")
if [ -z "$SAMBA_USER" ] || [ -z "$SAMBA_P" ]; then
    echo "credentials file incomplete" >&2
    exit 1
fi

mount -t cifs "//${SAMBA_SERVER}/${SHARE}" "$MOUNTPOINT" \
    -o "username=${SAMBA_USER},password=${SAMBA_P},soft,vers=3.1.1,sec=ntlmssp,uid=1001,gid=1001,file_mode=0644,dir_mode=0755,cache=loose,echo_interval=30,noserverino"

echo "[mount] //${SAMBA_SERVER}/${SHARE} → $MOUNTPOINT OK"