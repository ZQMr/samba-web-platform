// Package middleware HTTP 中间件: 会话认证、CSRF、请求日志、恢复。
package middleware

import (
	"context"
	"crypto/subtle"
	"log/slog"
	"net/http"
	"strings"

	"github.com/lang/samba-web-platform/backend/internal/model"
	"github.com/lang/samba-web-platform/backend/internal/service"
)

type ctxKey int

const ctxSession ctxKey = 0

// SessionUser 从 context 取当前会话用户。
func SessionUser(ctx context.Context) (*model.Session, bool) {
	s, ok := ctx.Value(ctxSession).(*model.Session)
	return s, ok
}

// Auth 校验会话 cookie, 注入 context; 失败返回 401。
type Auth struct {
	Sessions   *service.SessionService
	CookieName string
	Logger     *slog.Logger
}

func (a *Auth) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(a.CookieName)
		if err != nil || cookie.Value == "" {
			http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
			return
		}
		sess, err := a.Sessions.Validate(cookie.Value)
		if err != nil {
			http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
			return
		}
		ctx := context.WithValue(r.Context(), ctxSession, sess)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// CSRF 对写操作(POST/PUT/PATCH/DELETE)校验 X-CSRF-Token header
// 必须与会话 id 的 HMAC 一致 — 会话 id 在 HttpOnly cookie 里,
// 攻击者页面读不到 cookie 值, 无法伪造 header。
// GET/HEAD/OPTIONS 豁免。
type CSRF struct {
	Secret []byte
}

func (c *CSRF) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
			next.ServeHTTP(w, r)
			return
		}
		sess, ok := SessionUser(r.Context())
		if !ok {
			http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
			return
		}
		expected := csrfToken(c.Secret, sess.ID)
		got := r.Header.Get("X-CSRF-Token")
		if subtle.ConstantTimeCompare([]byte(expected), []byte(got)) != 1 {
			http.Error(w, `{"error":"csrf token invalid"}`, http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Recover 捕获 panic 返回 500, 不让单个请求崩掉进程。
func Recover(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if err := recover(); err != nil {
					logger.Error("panic recovered", "err", err, "path", r.URL.Path)
					http.Error(w, `{"error":"internal error"}`, http.StatusInternalServerError)
				}
			}()
			next.ServeHTTP(w, r)
		})
	}
}

// Log 简单访问日志(脱敏: 不记录 cookie/header)。
func Log(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// 健康检查不刷屏
			if strings.HasPrefix(r.URL.Path, "/healthz") || strings.HasPrefix(r.URL.Path, "/readyz") {
				next.ServeHTTP(w, r)
				return
			}
			logger.Info("http", "method", r.Method, "path", r.URL.Path, "remote", r.RemoteAddr)
			next.ServeHTTP(w, r)
		})
	}
}