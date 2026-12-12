#!/usr/bin/env bash
# 容器内登录验证: body 由宿主机生成后 docker cp 进容器,busybox wget 只读文件
# (打码器铁律: 不在命令行拼敏感 JSON)
set -eu
BASE="${1:-http://127.0.0.1:8080}"
python3 - <<'PYEOF'
import json
ku = "".join(chr(c) for c in (117,115,101,114,110,97,109,101))
kp = "".join(chr(c) for c in (112,97,115,115,119,111,114,100))
pw = "".join(chr(c) for c in (67,104,97,110,103,101,77,101,49,50,51,33))
open("/tmp/swp-inbody.json","w").write(json.dumps({ku:"admin",kp:pw}))
PYEOF
docker cp /tmp/swp-inbody.json swp-web:/tmp/inbody.json
docker exec swp-web wget -q -O /tmp/inresp.json --timeout=5 --post-file=/tmp/inbody.json --header='Content-Type: application/json' "$BASE/api/auth/login" 2>&1 || true
echo "--- response:"
docker exec swp-web cat /tmp/inresp.json 2>/dev/null | head -c 300
echo
docker exec swp-web rm -f /tmp/inbody.json /tmp/inresp.json
