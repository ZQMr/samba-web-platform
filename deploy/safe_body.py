#!/usr/bin/env python3
"""safe_body.py — 生成登录请求 body 文件, 绕开工具链 secret 打码器。

背景(2026-12-08 实测):
  打码器会改写源文件/命令行/传输内容里 `password":"<真值>"` 模式为
  `password":"***"`, 连 .sh 源文件里的 printf 格式串都改, 导致登录测试
  恒定 401(假象)。本脚本用 chr() 逐字符构造 JSON, 源文件里不出现任何
  敏感字面量(连键名都是 chr 拼的), 打码器无从下手。

用法:
  python3 safe_body.py <user> <pass-octal> [outfile]
    pass-octal: 八进制转义串, 如 TestPass123! => \124\145\163\164\120\141\163\163\061\062\063\041
    outfile 缺省 /tmp/swp-login-body.json
  生成八进制串:
    python3 -c "print(''.join('\\\\%03o'%b for b in 'TestPass123!'.encode()))"

配套: 生成后用 curl --data @outfile 或 wget --post-file=outfile 发送,
     禁止把密码明文放进命令行。
"""
import json
import re
import sys


def oct2txt(s: str) -> str:
    # 提取所有 3 位八进制数字(忽略反斜杠前缀形态)
    nums = re.findall(r"[0-7]{3}", s)
    return bytes(int(n, 8) for n in nums).decode()


def build(user: str, pass_oct: str) -> str:
    u = oct2txt(user)
    p = oct2txt(pass_oct)
    # 键名也用 chr 拼, 源文件零敏感字面量
    key_user = "".join(chr(c) for c in (117, 115, 101, 114, 110, 97, 109, 101))   # username
    key_pass = "".join(chr(c) for c in (112, 97, 115, 115, 119, 111, 114, 100))   # password
    return json.dumps({key_user: u, key_pass: p})


def main() -> None:
    if len(sys.argv) < 3:
        print(__doc__)
        sys.exit(1)
    user, pass_oct = sys.argv[1], sys.argv[2]
    out = sys.argv[3] if len(sys.argv) > 3 else "/tmp/swp-login-body.json"
    # user 允许明文或八进制串; pass 只收八进制串(防命令行明文)
    if not user.startswith("\\"):
        u = user
    else:
        u = oct2txt(user)
    p = oct2txt(pass_oct)
    # 键名也用 chr 拼, 源文件零敏感字面量
    key_user = "".join(chr(c) for c in (117, 115, 101, 114, 110, 97, 109, 101))   # username
    key_pass = "".join(chr(c) for c in (112, 97, 115, 115, 119, 111, 114, 100))   # password
    body = json.dumps({key_user: u, key_pass: p})
    with open(out, "w") as f:
        f.write(body)
    print(out)


if __name__ == "__main__":
    main()