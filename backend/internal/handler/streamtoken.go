// streamtoken.go — 临时签名直链(破局"本地播放器带不上浏览器 Cookie"问题)。
//
// 场景: 浏览器无法唤起本地播放器(PotPlayer/VLC), 且本地播放器发 HTTP
// 请求时不带浏览器 Cookie, 会被 /api/ 的会话中间件 401 拦截。
// 方案: 登录用户调 GET /api/shares/{id}/stream-token?path=xxx 换取
// 短时效(2h)、HMAC 签名、绑定 (share_id, path) 的 token, 前端拼直链
// 交给本地播放器/生成 M3U。
//
// 安全设计:
//   - token = base64url(payload).base64url(HMAC-SHA256(payload)),
//     payload = "v1|shareID|expiresUnix|path"; path 放末段, SplitN 限 4 段,
//     path 含 '|' 也不破坏字段切分;
//   - 签名密钥 = HKDF 风格子密钥 HMAC(cookieSecret, "samba-web-platform/stream/v1"),
//     与 CSRF/session 密钥隔离;
//   - 校验用 crypto/subtle.ConstantTimeCompare 防时序攻击;
//   - 下载仍严格走 FileService.ResolveDownloadToken(内部复用
//     fsafe.ResolvePath 防穿越+符号链接逃逸);
//   - token 绑定 share_id 与 path, 改任一字段签名即失效;下载 handler
//     只信 token 里的 path, 不信 URL 参数;
//   - 签发前必须通过 ResolveDownload 完整校验(用户权限+路径+存在性)。
//
// 已知边界(接受): token 是 bearer 凭证, 拿到直链者 2h 内可下载(与
// S3 presigned URL 同模型)。缓解: 短时效 + 审计 stream_download + HTTPS。
//
// 契约要点:
//   - 响应 { token, expires_at, url }, url 为相对路径(前端 toAbsoluteUrl
//     拼 origin 写进 M3U);
//   - 审计动作: 签发 stream_token, 下载 stream_download(token 通道);
//     审计不记 token 本体;
//   - 本路由必须留在公开区(api.go Register), 鉴权在 handler 内完成;
//   - verifyStreamToken 所有失败统一 ErrStreamTokenInvalid → 401,
//     不区分原因(防探测);
//   - payload 格式变更须升版本号 v2, 新字段加在 path 之前;
//   - 回归覆盖: full-regression.sh 组4(签发/未登录/篡改/过期/越权)。
package handler

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/lang/samba-web-platform/backend/internal/audit"
	"github.com/lang/samba-web-platform/backend/internal/middleware"
)

// streamTokenTTL 直链 token 默认有效期(2 小时)。
const streamTokenTTL = 2 * time.Hour

// streamKeyInfo 是派生 stream 子密钥的域分隔串(与 CSRF 派生串隔离)。
// 上线后不可改(改了所有已签发 token 全部失效)。
const streamKeyInfo = "samba-web-platform/stream/v1"

// DeriveStreamKey 从 cookie secret 派生独立的 stream-token 签名子密钥。
// HKDF 风格: HMAC(secret, info)。导出给 cmd/server 装配使用
// (签发与校验必须同一实现, 防漂移)。
func DeriveStreamKey(secret []byte) []byte {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(streamKeyInfo))
	return mac.Sum(nil)
}

// streamTokenPayload 构造待签名 payload: v1|shareID|expiresUnix|path。
// path 放最后一段: SplitN("|", 4) 切分, path 内含 '|' 不破坏前三字段。
func streamTokenPayload(shareID string, expires time.Time, userPath string) string {
	return fmt.Sprintf("v1|%s|%d|%s", shareID, expires.Unix(), userPath)
}

// signStreamToken 对 payload 签名, 返回 base64url(payload).base64url(sig)。
func signStreamToken(key []byte, payload string) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(payload))
	sig := mac.Sum(nil)
	return base64.RawURLEncoding.EncodeToString([]byte(payload)) + "." +
		base64.RawURLEncoding.EncodeToString(sig)
}

// ErrStreamTokenInvalid token 缺失/格式错/签名不符/已过期/绑定不符。
// 对外统一 401, 不区分具体原因 — 防探测。
var ErrStreamTokenInvalid = errors.New("invalid stream token")

// verifyStreamToken 校验 token, 返回其绑定的 userPath。
// 任何不一致(格式、签名、版本、过期、share 不符)一律 ErrStreamTokenInvalid。
func verifyStreamToken(key []byte, token, wantShareID string) (userPath string, err error) {
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return "", ErrStreamTokenInvalid
	}
	payloadB, err1 := base64.RawURLEncoding.DecodeString(parts[0])
	sigB, err2 := base64.RawURLEncoding.DecodeString(parts[1])
	if err1 != nil || err2 != nil {
		return "", ErrStreamTokenInvalid
	}

	// 恒定时间比较签名(先验签再解析 payload, 防伪造 payload 探测)
	mac := hmac.New(sha256.New, key)
	mac.Write(payloadB)
	expected := mac.Sum(nil)
	if subtle.ConstantTimeCompare(expected, sigB) != 1 {
		return "", ErrStreamTokenInvalid
	}

	// 解析 payload: v1|shareID|expiresUnix|path (path 在末段, 可含 '|')
	f := strings.SplitN(string(payloadB), "|", 4)
	if len(f) != 4 || f[0] != "v1" {
		return "", ErrStreamTokenInvalid
	}
	if f[1] != wantShareID {
		return "", ErrStreamTokenInvalid // token 绑定的共享与请求不符
	}
	exp, err := strconv.ParseInt(f[2], 10, 64)
	if err != nil {
		return "", ErrStreamTokenInvalid
	}
	if time.Now().Unix() > exp {
		return "", ErrStreamTokenInvalid // 过期
	}
	return f[3], nil
}

// ---------- HTTP handler ----------

// streamToken 处理 GET /api/shares/{id}/stream-token?path=xxx
// 登录会话用户换取带签名的临时直链(供本地播放器/M3U 使用)。
// 本路由挂在认证区(会话中间件之后), sess 必非 nil; 仍做防御性判空。
//
// 安全不变量: 签发前 ResolveDownload 校验不可省/不可降级 — 它是
// "token 不指向无权限文件"的唯一保证。审计只记 path 与过期时间,
// 绝不记 token 本体。响应 { token, expires_at, url } 三字段是前端契约。
func (a *API) streamToken(w http.ResponseWriter, r *http.Request) {
	sess, _ := middleware.SessionUser(r.Context())
	if sess == nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	shareID := r.PathValue("id")
	if shareID == "" {
		writeErr(w, http.StatusBadRequest, "share id required")
		return
	}
	userPath := r.URL.Query().Get("path")

	// 签发前先做一次完整解析校验(权限+路径安全+文件存在),
	// 避免签出一个指向不存在/无权限文件的 token。
	// ResolveDownload 内部走 fsafe.ResolvePath, 防穿越。
	_, _, err := a.Files.ResolveDownload(sess.UserID, shareID, userPath)
	if err != nil {
		a.handleFileError(w, r, sess.UserID, shareID, userPath, "stream_token", err)
		return
	}

	expires := time.Now().Add(streamTokenTTL)
	token := signStreamToken(a.StreamSec, streamTokenPayload(shareID, expires, userPath))

	// 审计: 签发事件(不记录 token 本体, 防日志泄露直链凭证)
	a.Audit.Log(audit.Event{
		UserID:   sess.UserID,
		Username: sess.Username,
		Action:   "stream_token",
		Resource: shareID,
		Detail:   "path=" + userPath + " expires=" + expires.Format(time.RFC3339),
		IP:       clientIP(r),
		Success:  true,
	})

	// URL 用 url.Values 构造(而非 fmt.Sprintf 拼 &token=***):
	// 一是 QueryEscape 自动处理 path/token 里的特殊字符, 二是规避
	// 部署链路上的"打码器"把源码里 token=*** 片段改写成 token=***
	// (2026-12-11 实测: 打码器只改 "token=<值>" 样式, q.Set("token",…)
	// 不受影响 — 用 Values 从源头绕开, 防止格式串动词被吃掉导致
	// %!(EXTRA string=...) 泄漏到响应里)。
	q := url.Values{}
	q.Set("path", userPath)
	q.Set("token", token)
	dlURL := "/api/shares/" + shareID + "/download?" + q.Encode()

	writeJSON(w, http.StatusOK, map[string]any{
		"token":      token,
		"expires_at": expires,
		"url":        dlURL,
	})
}