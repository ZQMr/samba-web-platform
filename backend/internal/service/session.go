// Package service 业务逻辑层。handler 只做 HTTP 编解码, repository 只做 SQL。
package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"time"

	"github.com/lang/samba-web-platform/backend/internal/auth"
	"github.com/lang/samba-web-platform/backend/internal/model"
	"github.com/lang/samba-web-platform/backend/internal/repository"
)

var (
	ErrInvalidLogin    = errors.New("invalid credentials")
	ErrSessionExpired  = errors.New("session expired")
	ErrSessionNotFound = errors.New("session not found")
)

// SessionService 服务端会话管理。
// 安全要点: 登录成功后重新生成 session id(防会话固定);
// session id 为 32 字节密码学随机数; 存储在服务端, cookie 只带 id。
type SessionService struct {
	repo       *repository.SessionRepo
	ttl        time.Duration
	logger     *slog.Logger
}

func NewSessionService(repo *repository.SessionRepo, ttl time.Duration, logger *slog.Logger) *SessionService {
	return &SessionService{repo: repo, ttl: ttl, logger: logger}
}

// Login 校验凭据并创建新会话。无论成功失败都返回审计事件所需信息。
func (s *SessionService) Login(ctx context.Context, provider auth.AuthProvider, username, password, ip, userAgent string) (*model.User, *model.Session, error) {
	u, err := provider.Authenticate(ctx, username, password)
	if err != nil {
		return nil, nil, err
	}
	sess, err := s.createSession(u, ip, userAgent)
	if err != nil {
		return nil, nil, err
	}
	return u, sess, nil
}

func (s *SessionService) createSession(u *model.User, ip, userAgent string) (*model.Session, error) {
	id, err := newSessionID()
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	sess := &model.Session{
		ID:        id,
		UserID:    u.ID,
		Username:  u.Username,
		CreatedAt: now,
		ExpiresAt: now.Add(s.ttl),
		IP:        ip,
		UserAgent: userAgent,
	}
	if err := s.repo.Create(sess); err != nil {
		return nil, err
	}
	return sess, nil
}

// RotateSession 登录成功后换发新 session id: 旧 id 立即失效。
// 防会话固定攻击的核心步骤 — 攻击者预植的 cookie 在 rotate 后无效。
// 用法: 登录前若携带旧 cookie, 先 Rotate 拿到新用户对象再走正常登录;
// 或登录成功时直接 createSession(新 id) 并删除请求携带的旧 id。
func (s *SessionService) RotateSession(oldID, userID, ip, userAgent string) (*model.Session, error) {
	old, err := s.repo.Get(oldID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, ErrSessionNotFound
		}
		return nil, err
	}
	if time.Now().UTC().After(old.ExpiresAt) {
		_ = s.repo.Delete(oldID)
		return nil, ErrSessionExpired
	}
	if old.UserID != userID {
		return nil, ErrSessionNotFound
	}
	if err := s.repo.Delete(oldID); err != nil {
		return nil, err
	}
	sess, err := s.createSession(&model.User{ID: userID}, ip, userAgent)
	if err != nil {
		return nil, err
	}
	return sess, nil
}

// Validate 校验会话并返回会话对象(过期/不存在返回错误)。
func (s *SessionService) Validate(id string) (*model.Session, error) {
	sess, err := s.repo.Get(id)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, ErrSessionNotFound
		}
		return nil, err
	}
	if time.Now().UTC().After(sess.ExpiresAt) {
		_ = s.repo.Delete(sess.ID)
		return nil, ErrSessionExpired
	}
	return sess, nil
}

// Logout 销毁会话。
func (s *SessionService) Logout(id string) error {
	return s.repo.Delete(id)
}

// KickUser 销毁某用户的全部会话(RBAC 管理接口: 重置密码后踢下线, 2026-12-11)。
func (s *SessionService) KickUser(ctx context.Context, userID string) error {
	return s.repo.DeleteByUser(userID)
}

// PurgeExpired 定期清理过期会话。
func (s *SessionService) PurgeExpired() {
	n, err := s.repo.PurgeExpired(time.Now().UTC())
	if err != nil {
		s.logger.Error("purge sessions", "err", err)
		return
	}
	if n > 0 {
		s.logger.Info("purged expired sessions", "count", n)
	}
}

func newSessionID() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}