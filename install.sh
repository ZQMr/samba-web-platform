# Samba Web 平台 — 一键部署脚本
# 用法: bash install.sh   (在仓库根目录执行)
#
# 做五件事:
#   1. 检查 docker / cifs-utils / openssl
#   2. 生成 deploy/.env(随机密钥 + samba 测试账号密码)与凭据占位文件
#   3. 创建基础挂载目录 /mnt/sambaweb-shares/
#   4. docker compose up -d --build
#   5. 轮询 /readyz 直到 200, 打印登录信息

set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
DEPLOY_DIR="$ROOT_DIR/deploy"
ENV_FILE="$DEPLOY_DIR/.env"
SHARE_BASE="${SAMBAWEB_SHARE_BASE:-/mnt/sambaweb-shares}"
ADMIN_USER="admin"
ADMIN_PASS="ChangeMe123!"

GREEN='\033[0;32m'; RED='\033[0;31m'; YELLOW='\033[1;33m'; NC='\033[0m'
info()  { echo -e "${GREEN}[install]${NC} $*"; }
warn()  { echo -e "${YELLOW}[install]${NC} $*"; }
die()   { echo -e "${RED}[install]${NC} $*" >&2; exit 1; }

# ---------------------------------------------------------------------------
# 1. 环境检查
# ---------------------------------------------------------------------------
info "检查运行环境..."

command -v docker >/dev/null 2>&1 || die "未安装 docker。请先安装: https://docs.docker.com/engine/install/ (Ubuntu/Debian: apt-get install docker.io docker-compose-plugin)"
docker compose version >/dev/null 2>&1 || docker-compose version >/dev/null 2>&1 || die "未安装 docker compose 插件(docker compose / docker-compose 任一可用即可)"

if ! command -v mount.cifs >/dev/null 2>&1; then
    warn "未检测到 cifs-utils(mount.cifs)。宿主机侧 CIFS 挂载会失败,"
    warn "容器内挂载不受影响(镜像自带)。安装: apt-get install -y cifs-utils"
fi

command -v openssl >/dev/null 2>&1 || die "未安装 openssl(生成随机密钥需要)。"

if ! docker info >/dev/null 2>&1; then
    die "docker 守护进程不可用(未启动或当前用户无权限)。试试: systemctl start docker 或用 sudo 运行本脚本。"
fi

# ---------------------------------------------------------------------------
# 2. 生成配置(.env + 凭据占位文件)
# ---------------------------------------------------------------------------
info "检查配置文件..."
RND1=$(openssl rand -hex 8)
RND2=$(openssl rand -hex 8)

if [ ! -f "$ENV_FILE" ]; then
    COOKIE_SECRET=$(openssl rand -hex 32)
    # samba 测试账号密码也随机生成, 避免全网默认值
    SAMBA_ADMIN_PASS="SwpA$(openssl rand -hex 6)"
    SAMBA_USER_PASS="SwpU$(openssl rand -hex 6)"
    umask 077
    cat > "$ENV_FILE" <<ENVEOF
# Samba Web 平台环境变量 — 由 install.sh 自动生成于 $(date '+%F %T')
# 请勿提交进 git(.gitignore 已排除)

# Cookie/CSRF/HMAC 派生根密钥
SAMBAWEB_COOKIE_SECRET=$COOKIE_SECRET

# 内置 samba 容器测试账号密码(testpub/testpriv 共享用, 与 Web 登录无关)
SWP_SAMBA_ADMIN_PASS=$SAMBA…ASS
SWP_SAMBA_USER_PASS=$SAMBA…ASS

# ---- 可选: 外部真实共享(留空则只用内置 testpub/testpriv)----
# SAMBA_REAL_SERVER=<NAS_IP>
# SAMBA_REAL_SHARES=<localname>:<remotename> ...
# SAMBA_NAS2_SERVER=<NAS2_IP>
# SAMBA_NAS2_SHARES=<localname>:<remotename> ...
ENVEOF
    chmod 600 "$ENV_FILE"
    info "已生成 $ENV_FILE (随机密钥 openssl rand -hex 32)"
else
    info ".env 已存在, 沿用现有配置(如需重新生成请先删除 $ENV_FILE)"
    # 校验必填项
    grep -q '^SAMBAWEB_COOKIE_SECRET=.\{32,\}' "$ENV_FILE" || die "$ENV_FILE 缺少 SAMBAWEB_COOKIE_SECRET, 参照 .env.example 补齐"
fi

# compose 里 USER_1/USER_2 是必填环境变量; 老 .env 没有这两项时补上
if ! grep -q '^SWP_SAMBA_ADMIN_PASS=' "$ENV_FILE"; then
    printf 'SWP_SAMBA_ADMIN_PASS=SwpA%s\n' "$RND1" >> "$ENV_FILE"
    printf 'SWP_SAMBA_USER_PASS=SwpU%s\n' "$RND2" >> "$ENV_FILE"
    warn "已向 .env 追加 SWP_SAMBA_*_PASS(随机值); 若 samba 容器已在运行且用旧密码, 请手动同步 deploy/samba/credentials"
fi

# 凭据占位文件(compose 以 bind mount 引用, 文件必须存在; 真值不入库)
mkdir -p "$DEPLOY_DIR/samba"
for f in credentials credentials-35 credentials-41; do
    cf="$DEPLOY_DIR/samba/$f"
    if [ ! -f "$cf" ]; then
        printf 'username=swp_admin\npassword=CHANGEME\n' > "$cf"
        chmod 600 "$cf"
        warn "已创建占位凭据文件 $cf — 挂载外部共享前请填入真实值"
    fi
done

# ---------------------------------------------------------------------------
# 3. 基础目录
# ---------------------------------------------------------------------------
info "创建挂载基础目录 $SHARE_BASE ..."
mkdir -p "$SHARE_BASE"

# ---------------------------------------------------------------------------
# 4. 构建并启动
# ---------------------------------------------------------------------------
info "docker compose up -d --build (首次构建较慢, 请耐心等待)..."
cd "$DEPLOY_DIR"
if docker compose version >/dev/null 2>&1; then
    docker compose up -d --build
else
    docker-compose up -d --build
fi

# ---------------------------------------------------------------------------
# 5. readyz 探针
# ---------------------------------------------------------------------------
info "等待服务就绪(/readyz)..."
READY_URL="http://127.0.0.1:8080/readyz"
for i in $(seq 1 60); do
    code=$(curl -s -o /dev/null -w '%{http_code}' -m 5 "$READY_URL" 2>/dev/null || echo 000)
    if [ "$code" = "200" ]; then
        break
    fi
    sleep 5
done

if [ "$code" != "200" ]; then
    die "服务未就绪(最后状态码 $code)。排查: cd $DEPLOY_DIR && docker compose logs web --tail 50"
fi

# 初始化管理员账号(initdb 幂等, 重复执行安全)
info "初始化管理员账号..."
docker compose exec -T web /app/initdb -config /app/config.yaml \
    -admin-user "$ADMIN_USER" -admin-pass "$ADMIN_PASS" >/dev/null 2>&1 \
    || warn "initdb 执行失败 — 若容器里已有账号可忽略; 否则手动执行: docker compose exec web /app/initdb -config /app/config.yaml -admin-user $ADMIN_USER -admin-pass '<自定密码>'"

echo
echo -e "${GREEN}=============================================${NC}"
echo -e "${GREEN}  ✅ 安装成功!${NC}"
echo -e "${GREEN}=============================================${NC}"
echo
echo "  访问入口:   http://<服务器IP>:8080"
echo "  默认账号:   $ADMIN_USER"
echo "  默认密码:   $ADMIN_PASS"
echo
echo -e "  ${YELLOW}⚠ 首次登录后请立即修改密码!(系统会强制弹窗要求改密)${NC}"
echo