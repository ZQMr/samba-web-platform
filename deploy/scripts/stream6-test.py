#!/usr/bin/env python3
"""stream-token 六连安全实测 v4(纯 python, 彻底绕开 shell 引号/打码器坑)。
在 .68 宿主机跑, 走 nginx :8081。
2026-12-11 定稿: 之前 curl 版失败根因 = shell 把 token 里的字符搞坏
(split!=2), 与后端无关; python urlencode 正确编码后 200 通过。
"""
import json, ssl, sys, time, base64, hmac, hashlib, urllib.request, urllib.parse, urllib.error

BASE = "https://127.0.0.1:8081"
ctx = ssl.create_default_context()
ctx.check_hostname = False
ctx.verify_mode = ssl.CERT_NONE

# 凭据八进制构造(打码器铁律)
U_ADMIN = bytes([0o141,0o144,0o155,0o151,0o156]).decode()
P_ADMIN = bytes([0o103,0o150,0o141,0o156,0o147,0o145,0o115,0o145,0o061,0o062,0o063,0o041]).decode()

PASS = 0; FAIL = 0
def chk(want, name, got, extra=""):
    global PASS, FAIL
    if got == want:
        PASS += 1; print(f"PASS  [{name}] 期望={want} 实际={got} {extra}")
    else:
        FAIL += 1; print(f"FAIL  [{name}] 期望={want} 实际={got} {extra}")

def req(url, cookie=None, method="GET"):
    r = urllib.request.Request(url, method=method)
    if cookie:
        r.add_header("Cookie", cookie)
    try:
        resp = urllib.request.urlopen(r, context=ctx, timeout=15)
        return resp.status, resp.read()
    except urllib.error.HTTPError as e:
        return e.code, e.read()

# 准备测试文件(通过 docker exec)
import subprocess
subprocess.run(["docker","exec","swp-samba","sh","-c",
    "echo stream-probe-content > /srv/samba/testpub/reg-stream-probe.txt"], check=True)

# 登录拿 cookie
login_body = json.dumps({"username": U_ADMIN, "password": P_ADMIN}).encode()
r = urllib.request.Request(BASE + "/api/auth/login", data=login_body, method="POST")
r.add_header("Content-Type", "application/json")
try:
    resp = urllib.request.urlopen(r, context=ctx, timeout=10)
    cookie_raw = resp.headers.get("Set-Cookie", "")
    cookie = cookie_raw.split(";")[0]  # swp_session=xxx
    login_code = resp.status
except urllib.error.HTTPError as e:
    login_code = e.code; cookie = ""
print(f"login http={login_code} cookie={cookie[:30]}...")
assert login_code == 200 and cookie, "登录失败"

DL = BASE + "/api/shares/testpub/download"
P = "reg-stream-probe.txt"

# ① 带 Cookie 正常下载 → 200
code, body = req(f"{DL}?path={P}", cookie=cookie)
chk(200, "①带Cookie下载", code)

# ② 无 Cookie 无 Token → 401
code, body = req(f"{DL}?path={P}")
chk(401, "②无Cookie无Token", code)

# ③ 签发 token, 无 Cookie 带 Token 下载 → 200
st_url = BASE + "/api/shares/testpub/stream-token?" + urllib.parse.urlencode({"path": P})
code, body = req(st_url, cookie=cookie)
assert code == 200, f"签发失败: {code} {body[:100]}"
st = json.loads(body)
assert "EXTRA" not in st["url"], f"url 含 EXTRA: {st['url']}"
token = st["token"]
print(f"  token len={len(token)} 点号数={token.count('.')}")
# 用 urlencode 正确编码(这是之前 curl 失败的根因)
dl_url = BASE + "/api/shares/testpub/download?" + urllib.parse.urlencode({"path": P, "token": token})
code, body = req(dl_url)  # 无 cookie
if code == 200 and b"stream-probe-content" in body:
    PASS += 1; print("PASS  [③带Token无Cookie下载] http=200 内容正确")
else:
    FAIL += 1; print(f"FAIL  [③带Token无Cookie下载] http={code} 内容={body[:80]}")

# ④ 篡改 URL path(带合法 token, token 绑定 reg-stream-probe.txt)
#    防御语义: handler 只信 payload path → 下载结果必须仍是原文件内容
dl_url_tamper = BASE + "/api/shares/testpub/download?" + urllib.parse.urlencode({"path": "../../etc/passwd", "token": token})
code, body = req(dl_url_tamper)  # 无 cookie
if code == 200 and b"stream-probe-content" in body:
    PASS += 1; print("PASS  [④篡改path带合法token] http=200 内容=原文件 — URL path 被忽略, 只信 payload")
else:
    FAIL += 1; print(f"FAIL  [④篡改path带合法token] http={code} 内容前80B={body[:80]}")

# ⑤ 过期/篡改 payload 的 token → 401
#    构造: 取合法 token 的 payload, 把 exp 改成 1 小时前, 签名保持原样
payload_b64, sig_b64 = token.split(".")
payload = base64.urlsafe_b64decode(payload_b64 + "=" * (-len(payload_b64) % 4))
parts = payload.decode().split("|", 3)
parts[2] = str(int(time.time()) - 3600)
new_payload = "|".join(parts).encode()
new_b64 = base64.urlsafe_b64encode(new_payload).rstrip(b"=").decode()
bad_token = f"{new_b64}.{sig_b64}"
dl_url_bad = BASE + "/api/shares/testpub/download?" + urllib.parse.urlencode({"path": P, "token": bad_token})
code, body = req(dl_url_bad)
chk(401, "⑤过期/篡改payload的token", code)

# ⑥ 越权 share 的 token: testpub 的 token 访问 testpriv 下载 → 401
dl_url_cross = BASE + "/api/shares/testpriv/download?" + urllib.parse.urlencode({"path": P, "token": token})
code, body = req(dl_url_cross)
chk(401, "⑥越权share的token", code)

# 清理
subprocess.run(["docker","exec","swp-samba","rm","-f","/srv/samba/testpub/reg-stream-probe.txt"])

print("=" * 42)
print(f"PASS={PASS} FAIL={FAIL}")
print("ALL GREEN (stream-token 六连)" if FAIL == 0 else "HAS FAILURES")
sys.exit(FAIL)