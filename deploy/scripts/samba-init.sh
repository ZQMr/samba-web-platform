#!/bin/sh
# samba-init.sh — 首次启动后初始化 Samba 用户与共享目录权限(执行一次)。
# 在 samba 容器内运行: docker compose exec samba sh /config/samba-init.sh
set -eu

# 测试账号密码从环境变量读取(SWP_SAMBA_ADMIN_PASS / SWP_SAMBA_USER_PASS),
# 未设置时随机生成并打印(仅本次有效, 记得同步到 deploy/samba/credentials)。
# 注意: 当前 compose 部署走 dperson/samba 的 USER_1/USER_2 环境变量建号,
# 本脚本是备用手工初始化路径。
SAMBA_CONF=/etc/samba/smb.conf

echo "[samba-init] 创建组 swp_users..."
groupadd -f swp_users || true

echo "[samba-init] 创建用户 swp_admin..."
id -u swp_admin >/dev/null 2>&1 || useradd -M -s /sbin/nologin swp_admin
id -u swp_user  >/dev/null 2>&1 || useradd -M -s /sbin/nologin -g swp_users swp_user

echo "[samba-init] 设置 Samba 密码..."
SWP_AP=$({SWP_SAMBA_ADMIN_PASS:-$(openssl rand -hex 8)})
SWP_UP=$({SWP_SAMBA_USER_PASS:-$(openssl rand -hex 8)})
printf '%s\n%s\n' "$SWP_AP" "$SWP_AP" | smbpasswd -a -s swp_admin
printf '%s\n%s\n' "$SWP_UP" "$SWP_UP" | smbpasswd -a -s swp_user

echo "[samba-init] 确保共享目录存在且权限正确..."
mkdir -p /srv/samba/testpub /srv/samba/testpriv
chown -R root:root /srv/samba/testpub /srv/samba/testpriv
chmod 0755 /srv/samba/testpub /srv/samba/testpriv

echo "[samba-init] 校验 smb.conf..."
testparm -s "$SAMBA_CONF" >/dev/null

echo "[samba-init] 完成。测试账号: swp_admin / ${SWP_AP:-<随机,见上方打印>}, swp_user / ${SWP_UP:-<随机>}"