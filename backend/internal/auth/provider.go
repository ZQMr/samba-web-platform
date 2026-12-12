// Package auth 可插拔认证。AuthProvider 接口 + LocalProvider 实现,
// SambaProvider / LDAPProvider 预留空实现(编译通过, 运行时报未启用)。
package auth

import (
	"context"
	"errors"
	"fmt"

	"golang.org/x/crypto/bcrypt"

	"github.com/lang/samba-web-platform/backend/internal/model"
	"github.com/lang/samba-web-platform/backend/internal/repository"
)

var (
	ErrInvalidCredentials = errors.New("invalid credentials")
	ErrUserDisabled       = errors.New("user disabled")
	ErrProviderNotEnabled = errors.New("auth provider not enabled")
)

// AuthProvider 认证抽象。所有实现必须无状态(会话由 SessionService 管理)。
type AuthProvider interface {
	// Name 返回 provider 标识(local/samba/ldap), 与配置 auth.provider 对应。
	Name() string
	// Authenticate 校验凭据。成功返回用户(可能刚创建, 如 LDAP 首次登录 JIT),
	// 失败返回 ErrInvalidCredentials。实现不得泄露"用户不存在"vs"密码错误"的差异。
	Authenticate(ctx context.Context, username, password string) (*model.User, error)
}

// ---------- LocalProvider ----------

// LocalProvider 本地账号: 密码 bcrypt 存业务库 users 表。
type LocalProvider struct {
	users      *repository.UserRepo
	bcryptCost int
}

func NewLocalProvider(users *repository.UserRepo, bcryptCost int) *LocalProvider {
	if bcryptCost <= 0 {
		bcryptCost = 10
	}
	return &LocalProvider{users: users, bcryptCost: bcryptCost}
}

func (p *LocalProvider) Name() string { return "local" }

func (p *LocalProvider) Authenticate(ctx context.Context, username, password string) (*model.User, error) {
	u, err := p.users.GetByUsername(username)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			// 恒定时间: 对假 hash 做一次 bcrypt, 防用户枚举时序攻击
			bcrypt.CompareHashAndPassword(fakeHash, []byte(password))
			return nil, ErrInvalidCredentials
		}
		return nil, err
	}
	if u.Status != "active" {
		return nil, ErrUserDisabled
	}
	if u.PasswordHash == "" {
		return nil, ErrInvalidCredentials
	}
	if err := bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(password)); err != nil {
		return nil, ErrInvalidCredentials
	}
	return u, nil
}

// HashPassword 供用户初始化/改密使用。
func HashPassword(password string, cost int) (string, error) {
	if cost <= 0 || cost > 15 {
		cost = 10
	}
	h, err := bcrypt.GenerateFromPassword([]byte(password), cost)
	return string(h), err
}

// fakeHash 是一个合法的 bcrypt hash(密码随机), 用于恒定时间假校验。
var fakeHash, _ = bcrypt.GenerateFromPassword([]byte("swp-timing-equalizer-do-not-use"), 10)

// ---------- SambaProvider (预留) ----------

// SambaProvider 通过 SMB 协议验证凭据(用用户密码尝试建立 SMB 树连接)。
// TODO(阶段2+): 实现要点 —
//  1. 用 smbclient/go-smb2 以 username+password 对目标 share 做 TreeConnect;
//  2. 成功即认证通过, 用户不存在时 JIT 创建本地影子用户(auth_source=samba);
//  3. 需要配置: samba server 地址 + 探测用共享名;
//  4. 注意: AD 域账号密码验证建议直接 LDAP bind, 不走 SMB(见 LDAPProvider)。
type SambaProvider struct{}

func NewSambaProvider() *SambaProvider { return &SambaProvider{} }
func (p *SambaProvider) Name() string  { return "samba" }
func (p *SambaProvider) Authenticate(ctx context.Context, username, password string) (*model.User, error) {
	return nil, fmt.Errorf("%s: %w", p.Name(), ErrProviderNotEnabled)
}

// ---------- LDAPProvider (预留) ----------

// LDAPProvider 对接 AD/LDAP: simple bind 验证 + 组→共享映射同步。
// TODO(阶段2+): 实现要点 —
//  1. ldap.Bind(usernameDN, password) 验证;
//  2. 需要配置: URL, bindDN 模板(如 {username}@example.com 或 uid={username},ou=people,...),
//     BaseDN, 用户过滤(&(objectClass=person)(uid={username}));
//  3. JIT 用户: 首次登录创建影子用户, display_name 从 LDAP cn 拉;
//  4. 组映射: 登录成功后同步 LDAP 组 → user_share_access(二期, 替代手工 Grant);
//  5. DC 抖动容灾: 验证结果短缓存(5min), DC 全挂时已登录会话不立即失效。
type LDAPProvider struct{}

func NewLDAPProvider() *LDAPProvider { return &LDAPProvider{} }
func (p *LDAPProvider) Name() string { return "ldap" }
func (p *LDAPProvider) Authenticate(ctx context.Context, username, password string) (*model.User, error) {
	return nil, fmt.Errorf("%s: %w", p.Name(), ErrProviderNotEnabled)
}

// ---------- 工厂 ----------

// NewProvider 按配置名构造 provider。未知名字报错(不静默回退)。
func NewProvider(name string, users *repository.UserRepo, bcryptCost int) (AuthProvider, error) {
	switch name {
	case "local":
		return NewLocalProvider(users, bcryptCost), nil
	case "samba":
		return NewSambaProvider(), nil
	case "ldap":
		return NewLDAPProvider(), nil
	default:
		return nil, fmt.Errorf("unknown auth provider: %q", name)
	}
}