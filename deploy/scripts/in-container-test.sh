#!/bin/sh
# in-container-test.sh — 在 web 容器内跑的登录相关验收用例(全走八进制绕打码器)。
# 用法: docker exec swp-web sh /tmp/in-container-test.sh
# 前提: /tmp/login-body.json(正确密码) 与 /tmp/login-body-wrong.json(错误密码) 已就位。
set -u

BASE="http://127.0.0.1:8080"
CT="Content-Type: application/json"
PASS=0; FAIL=0

ok()   { PASS=$((PASS+1)); echo "PASS: $1"; }
bad()  { FAIL=$((FAIL+1)); echo "FAIL: $1"; }

# busybox wget 不吐错误 body, 用 -S 抓状态行 + 单独抓 body 文件
get_status() { # $@=wget args
    wget -S -O /dev/null --timeout=5 "$@" 2>&1 | grep -o 'HTTP/[0-9.]* [0-9]*' | head -1 | awk '{print $2}'
}
# 抓 Set-Cookie 里的 session id(busybox wget 无 --save-cookies)
sid_of() { # $@=wget args (登录请求)
    wget -S -O /dev/null --timeout=5 "$@" 2>&1 | grep -i 'set-cookie' | head -1 | sed 's/.*swp_session=\([a-f0-9]*\).*/\1/'
}

echo "=== 1. 登录成功(正确密码) ==="
wget -q -O /tmp/r1.json --timeout=5 --post-file=/tmp/login-body.json --header="$CT" "$BASE/api/auth/login" 2>/dev/null
S1=$(get_status "$BASE/api/auth/login" --post-file=/tmp/login-body.json --header="$CT")
if [ "$S1" = "200" ] && grep -q '"username":"admin"' /tmp/r1.json 2>/dev/null; then
    ok "login 200 + user=admin"
else
    bad "login status=$S1 body=$(head -c 120 /tmp/r1.json 2>/dev/null)"
fi

echo "=== 2. 错密码 401 同文案 ==="
S2=$(get_status "$BASE/api/auth/login" --post-file=/tmp/login-body-wrong.json --header="$CT")
if [ "$S2" = "401" ]; then ok "wrong-pass 401"; else bad "wrong-pass status=$S2"; fi

echo "=== 3. 未登录 401 ==="
S3=$(get_status "$BASE/api/me")
if [ "$S3" = "401" ]; then ok "no-auth /api/me 401"; else bad "no-auth status=$S3"; fi

echo "=== 4. 会话固定防护 ==="
OLD_SID=$(sid_of "$BASE/api/auth/login" --post-file=/tmp/login-body.json --header="$CT")
if [ -z "$OLD_SID" ]; then bad "session-fix: no cookie captured"; else
    # 4b. 带旧 cookie 重新登录 -> 应发新 cookie
    NEW_SID=$(sid_of "$BASE/api/auth/login" --post-file=/tmp/login-body.json --header="$CT" --header="Cookie: swp_session=$OLD_SID")
    if [ -n "$NEW_SID" ] && [ "$NEW_SID" != "$OLD_SID" ]; then
        ok "session-fix: new sid != old sid"
        # 4c. 旧 cookie 访问 /api/me 应 401
        S4=$(get_status "$BASE/api/me" --header="Cookie: swp_session=$OLD_SID")
        if [ "$S4" = "401" ]; then ok "session-fix: old cookie rejected"; else bad "session-fix: old cookie status=$S4"; fi
    else
        bad "session-fix: sid not rotated (old=$OLD_SID new=$NEW_SID)"
    fi
fi

echo "=== 5. CSRF ==="
# 5a. 已登录但无 X-CSRF-Token 的写操作 -> 403
if [ -n "${NEW_SID:-}" ]; then
    S5=$(get_status "$BASE/api/auth/logout" --header="Cookie: swp_session=$NEW_SID" --post-data='{}' --header="$CT")
    if [ "$S5" = "403" ]; then ok "csrf: missing token 403"; else bad "csrf: missing token status=$S5"; fi
    # 5b. 带正确 token -> 200
    TOK=$(wget -q -O- --timeout=5 --header="Cookie: swp_session=$NEW_SID" "$BASE/api/csrf" 2>/dev/null | sed 's/.*"token":"\([a-f0-9]*\)".*/\1/')
    if [ -n "$TOK" ]; then
        S6=$(get_status "$BASE/api/auth/logout" --header="Cookie: swp_session=$NEW_SID" --header="X-CSRF-Token: $TOK" --post-data='{}' --header="$CT")
        if [ "$S6" = "200" ]; then ok "csrf: valid token 200"; else bad "csrf: valid token status=$S6"; fi
    else
        bad "csrf: cannot fetch token"
    fi
else
    bad "csrf: no session"
fi

echo "=== RESULT: PASS=$PASS FAIL=$FAIL ==="
[ "$FAIL" = "0" ]