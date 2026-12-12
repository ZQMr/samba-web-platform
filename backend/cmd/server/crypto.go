package main

import (
	"crypto/hmac"
	"crypto/sha256"
)

// deriveCSRFKey 从 cookie secret 派生独立的 CSRF 子密钥。
// 用 HKDF 风格: HMAC(secret, "samba-web-platform/csrf/v1")。
// 目的: CSRF token 派生密钥与 session/cookie 签名密钥隔离, 一个泄露不连坐。
func deriveCSRFKey(secret []byte) []byte {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte("samba-web-platform/csrf/v1"))
	return mac.Sum(nil)
}

// 注: stream-token 签名子密钥的派生在 handler 包(DeriveStreamKey),
// main.go 直接调 handler.DeriveStreamKey — 签发与校验同一实现, 防漂移。