#!/bin/bash
# conc-rename-test.sh — 并发重命名测试: 20 轮, 每轮两个并发 rename 同一源文件到不同目标。
# 判定: 每轮必须恰好一个 200, 另一个 409 或 404(源已被移走), 且文件不丢失。
set -u
BASE="http://127.0.0.1:8080"
TOK=$(cat /tmp/swp-tok.env | cut -d= -f2)
PASS=0; FAIL=0; LOST=0

for i in $(seq 1 20); do
  # 每轮重置源文件
  docker exec swp-samba sh -c "echo payload-$i > /srv/samba/testpub/conc-src.txt && chown 1001:1001 /srv/samba/testpub/conc-src.txt" 2>/dev/null
  sleep 0.3

  # 两个并发 rename(后台+wait 收状态码)
  curl -s -o /dev/null -w "%{http_code}" -b /tmp/cookies.txt -X POST \
    -H "Content-Type: application/json" -H "X-CSRF-Token: $TOK" \
    -d '{"old_path":"conc-src.txt","new_path":"conc-a.txt"}' \
    "$BASE/api/shares/testpub/rename" > /tmp/c1.txt &
  P1=$!
  curl -s -o /dev/null -w "%{http_code}" -b /tmp/cookies.txt -X POST \
    -H "Content-Type: application/json" -H "X-CSRF-Token: $TOK" \
    -d '{"old_path":"conc-src.txt","new_path":"conc-b.txt"}' \
    "$BASE/api/shares/testpub/rename" > /tmp/c2.txt &
  P2=$!
  wait $P1 $P2
  C1=$(cat /tmp/c1.txt); C2=$(cat /tmp/c2.txt)

  N200=0
  [ "$C1" = "200" ] && N200=$((N200+1))
  [ "$C2" = "200" ] && N200=$((N200+1))

  # 文件不丢失: conc-a 或 conc-b 必有一个存在
  EXISTS=0
  docker exec swp-samba sh -c "test -f /srv/samba/testpub/conc-a.txt -o -f /srv/samba/testpub/conc-b.txt" 2>/dev/null && EXISTS=1

  if [ "$N200" = "1" ] && [ "$EXISTS" = "1" ]; then
    PASS=$((PASS+1))
  else
    FAIL=$((FAIL+1))
    [ "$EXISTS" = "0" ] && LOST=$((LOST+1))
    echo "round $i: codes=[$C1,$C2] n200=$N200 exists=$EXISTS"
  fi

  # 清理本轮产物
  docker exec swp-samba sh -c "rm -f /srv/samba/testpub/conc-a.txt /srv/samba/testpub/conc-b.txt /srv/samba/testpub/conc-src.txt" 2>/dev/null
done

echo "RESULT: PASS=$PASS FAIL=$FAIL LOST=$LOST (20 rounds)"
[ "$FAIL" = "0" ] && [ "$LOST" = "0" ]