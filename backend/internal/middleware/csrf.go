package middleware

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
)

// csrfToken 派生会话绑定的 CSRF token: HMAC(secret, sessionID)。
// 前端从 /api/csrf 端点获取(该端点本身要求已登录), 写操作时放 X-CSRF-Token header。
func csrfToken(secret []byte, sessionID string) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(sessionID))
	return hex.EncodeToString(mac.Sum(nil))
}