// rbacserv.go — RBAC 业务服务(2026-12-11 新增)。
//
// 权限解析链(唯一权威路径, fail-closed):
//   User → user_roles → roles → role_share_access → Share
//
// 安全不变量:
//   1. 任何一环缺失(DB 出错、用户无角色、角色无授权)一律返回"无权限";
//   2. admin 是保留角色名(model.AdminRoleName): 不可删除、不可改名、
//      不可把最后一个 admin 用户降级/摘除;
//   3. IsAdmin 判定 = 用户持有名为 admin 的角色(不再看 username 硬编码);
//   4. 本服务不缓存权限结果 — 管理接口改完权限立即生效(下次请求即按新权限),
//      避免缓存一致性问题(MVP 规模下每次请求多几条 indexed 查询可接受)。
package service

import (
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/lang/samba-web-platform/backend/internal/fsafe"
	"github.com/lang/samba-web-platform/backend/internal/model"
	"github.com/lang/samba-web-platform/backend/internal/repository"
)

var (
	ErrRoleNotFound     = errors.New("role not found")
	ErrBuiltinProtected = errors.New("builtin role is protected (cannot delete/rename/demote)")
	ErrLastAdmin        = errors.New("cannot remove the last admin user")
	ErrShareNotFound    = errors.New("share not found")
	ErrInvalidRoleName  = errors.New("invalid role name")
)

// RBACService 角色/授权/用户-角色绑定的业务规则。
type RBACService struct {
	roles      *repository.RoleRepo
	roleAccess *repository.RoleAccessRepo
	userRoles  *repository.UserRoleRepo
	shares     *repository.ShareRepo
}

func NewRBACService(roles *repository.RoleRepo, roleAccess *repository.RoleAccessRepo,
	userRoles *repository.UserRoleRepo, shares *repository.ShareRepo) *RBACService {
	return &RBACService{roles: roles, roleAccess: roleAccess, userRoles: userRoles, shares: shares}
}

// ---------- 权限解析(fail-closed) ----------

// ResolveUserAccess 返回用户在某共享上、指定路径处的最终读写权限。
// 多角色取并集(任一角色授予即放行); can_write 仅在 can_read 为真时有意义。
// userPath 是共享内相对路径(目录级 ACL, 2026-12-11): 每条授权的
// allowed_path 必须覆盖 userPath 才参与并集("/"=整盘, "/MUSIC"=仅该子树)。
// 出错、无任何授权、或所有授权都不覆盖该路径 → (false,false), 绝不放行。
func (s *RBACService) ResolveUserAccess(userID, shareID, userPath string) (canRead, canWrite bool, err error) {
	roles, err := s.userRoles.ListRolesByUser(userID)
	if err != nil {
		return false, false, fmt.Errorf("rbac list roles: %w", err)
	}
	for _, rl := range roles {
		accs, err := s.roleAccess.ListByRole(rl.ID)
		if err != nil {
			return false, false, fmt.Errorf("rbac list role access: %w", err)
		}
		for _, a := range accs {
			if a.ShareID != shareID {
				continue
			}
			// 目录级 ACL(根路径例外): userPath=="" 时任何可读授权都参与
			// (共享要出现在列表里, 用户才能导航进授权子树); 非根路径必须
			// WithinACL 覆盖。与 ResolveUserAccess 的根例外语义保持一致。
			// 🔴 写权限在根路径上不参与: 写必须落在授权子树内, can_write
			// 由子树路径解析决定(根上 mkdir/rename 目标一律走非根路径校验)。
			if userPath == "" {
				if a.CanRead {
					canRead = true
				}
				continue
			}
			if !fsafe.WithinACL(a.AllowedPath, userPath) {
				continue
			}
			if a.CanRead {
				canRead = true
			}
			if a.CanWrite {
				canWrite = true
			}
		}
	}
	if !canRead {
		canWrite = false // 无读必无写(fail-closed)
	}
	return canRead, canWrite, nil
}

// UserACLs RBACResolver/aclFilter 接口的 ListDir 过滤成员: 返回用户在某共享上
// 全部"可读"授权的 allowed_path(归一化去重; "/" 整盘授权被 ACLRoots 剔除
// — 调用方见空列表即按整盘语义不过滤)。fail-closed: 出错向上传播。
func (s *RBACService) UserACLs(userID, shareID string) ([]string, error) {
	roles, err := s.userRoles.ListRolesByUser(userID)
	if err != nil {
		return nil, fmt.Errorf("rbac list roles: %w", err)
	}
	var raw []string
	for _, rl := range roles {
		accs, err := s.roleAccess.ListByRole(rl.ID)
		if err != nil {
			return nil, fmt.Errorf("rbac list role access: %w", err)
		}
		for _, a := range accs {
			if a.ShareID == shareID && a.CanRead {
				raw = append(raw, a.AllowedPath)
			}
		}
	}
	return fsafe.ACLRoots(raw), nil
}

// ListAccessibleShares 返回用户可读的全部共享授权(角色并集)。
func (s *RBACService) ListAccessibleShares(userID string) ([]model.RoleShareAccess, error) {
	roles, err := s.userRoles.ListRolesByUser(userID)
	if err != nil {
		return nil, fmt.Errorf("rbac list roles: %w", err)
	}
	seen := map[string]model.RoleShareAccess{}
	for _, rl := range roles {
		accs, err := s.roleAccess.ListByRole(rl.ID)
		if err != nil {
			return nil, fmt.Errorf("rbac list role access: %w", err)
		}
		for _, a := range accs {
			if !a.CanRead {
				continue
			}
			prev, ok := seen[a.ShareID]
			if !ok {
				seen[a.ShareID] = a
				continue
			}
			prev.CanWrite = prev.CanWrite || a.CanWrite
			seen[a.ShareID] = prev
		}
	}
	out := make([]model.RoleShareAccess, 0, len(seen))
	for _, a := range seen {
		out = append(out, a)
	}
	return out, nil
}

// IsAdmin 判定用户是否超级管理员(持有保留 admin 角色)。
// fail-closed: 查询出错按"非管理员"处理。
func (s *RBACService) IsAdmin(userID string) bool {
	roles, err := s.userRoles.ListRolesByUser(userID)
	if err != nil {
		return false
	}
	for _, rl := range roles {
		if rl.Name == model.AdminRoleName {
			return true
		}
	}
	return false
}

// UserRoles 返回用户的角色列表(个人中心显示用)。
func (s *RBACService) UserRoles(userID string) ([]model.Role, error) {
	return s.userRoles.ListRolesByUser(userID)
}

// ---------- 角色管理(admin only, handler 层强制) ----------

func validRoleName(name string) bool {
	if len(name) < 2 || len(name) > 32 {
		return false
	}
	for _, c := range name {
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-'
		if !ok {
			return false
		}
	}
	return true
}

// CreateRole 新建角色。name 唯一; admin 保留名不允许抢注。
func (s *RBACService) CreateRole(name, displayName, description string) (*model.Role, error) {
	if !validRoleName(name) {
		return nil, ErrInvalidRoleName
	}
	if _, err := s.roles.GetByName(name); err == nil {
		return nil, fmt.Errorf("role %q already exists", name)
	} else if !errors.Is(err, repository.ErrNotFound) {
		return nil, err
	}
	now := time.Now().UTC()
	rl := &model.Role{
		ID: uuid.NewString(), Name: name, DisplayName: displayName,
		Description: description, IsBuiltin: false, CreatedAt: now, UpdatedAt: now,
	}
	if err := s.roles.Create(rl); err != nil {
		return nil, err
	}
	return rl, nil
}

// UpdateRole 改显示名/描述。保留角色禁改名(name 不可变), 只允许改描述。
func (s *RBACService) UpdateRole(id, displayName, description string) (*model.Role, error) {
	rl, err := s.roles.GetByID(id)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, ErrRoleNotFound
		}
		return nil, err
	}
	if rl.IsBuiltin || rl.Name == model.AdminRoleName {
		// 保留角色: 名称锁定, 仅描述可改
		if err := s.roles.UpdateMeta(id, rl.Name, displayName, description, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
			return nil, err
		}
		rl.DisplayName, rl.Description = displayName, description
		return rl, nil
	}
	if !validRoleName(rl.Name) {
		return nil, ErrInvalidRoleName
	}
	if err := s.roles.UpdateMeta(id, rl.Name, displayName, description, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		return nil, err
	}
	rl.DisplayName, rl.Description = displayName, description
	return rl, nil
}

// DeleteRole 删除角色(级联删授权与用户绑定)。保留 admin 角色拒删。
// 2026-12-11 review P2: 级联清理包 BEGIN IMMEDIATE 事务 — 中途失败全回滚,
// 不留"半清理"状态(绑定删了一半/授权残留); IMMEDIATE 先拿写锁,
// 并发删同一角色时第二个事务等待而非交错。
func (s *RBACService) DeleteRole(id string) error {
	rl, err := s.roles.GetByID(id)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return ErrRoleNotFound
		}
		return err
	}
	if rl.IsBuiltin || rl.Name == model.AdminRoleName {
		return ErrBuiltinProtected
	}
	tx, err := s.userRoles.BeginImmediate()
	if err != nil {
		return err
	}
	defer tx.Rollback() // 已提交后调用是 no-op
	userIDs, err := s.userRoles.ListUserIDsByRoleTx(tx, id)
	if err != nil {
		return err
	}
	for _, uid := range userIDs {
		if err := s.userRoles.UnassignTx(tx, uid, id); err != nil {
			return err
		}
	}
	accs, err := s.roleAccess.ListByRoleTx(tx, id)
	if err != nil {
		return err
	}
	for _, a := range accs {
		if err := s.roleAccess.RevokeTx(tx, a.RoleID, a.ShareID); err != nil {
			return err
		}
	}
	if err := s.roles.DeleteTx(tx, id); err != nil {
		return err
	}
	return tx.Commit()
}

// SetRoleShareAccess 全量覆盖角色的共享授权(前端勾选语义: 传什么留什么)。
// can_write  without can_read 会被抬升为"读+写"(写权限蕴含可读, fail-open 方向收紧)。
// 2026-12-11 review P2: "清旧授权+灌新授权"包 BEGIN IMMEDIATE 事务 —
// 要么全成功要么全回滚, 中途失败不再留下"角色零授权"的中间态;
// 并发覆盖同一角色时后到的事务等写锁, 结果 = 后写覆盖先写(不再是并集交错)。
func (s *RBACService) SetRoleShareAccess(roleID string, grants []model.RoleShareAccess) error {
	if _, err := s.roles.GetByID(roleID); err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return ErrRoleNotFound
		}
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	// 校验 share 都在册
	active, err := s.shares.ListActive()
	if err != nil {
		return err
	}
	valid := map[string]bool{}
	for _, sh := range active {
		valid[sh.ShareID] = true
	}
	// 注意: 必须用索引迭代 — `for _, g := range` 的 g 是副本,
	// 改 g.AllowedPath 不会写回原 slice(2026-12-11 单测实锤抓包)。
	for i := range grants {
		if !valid[grants[i].ShareID] {
			return fmt.Errorf("%w: %s", ErrShareNotFound, grants[i].ShareID)
		}
		// 目录级 ACL 归一化+校验(2026-12-11): 非法值直接拒收, 绝不落库。
		// ""/"." → "/"; "/MUSIC/" → "/MUSIC"; 含 ".." / 空字节 / 反斜杠 → 400。
		np, err := fsafe.NormalizeACLPath(grants[i].AllowedPath)
		if err != nil {
			return fmt.Errorf("invalid allowed_path for share %s: %w", grants[i].ShareID, err)
		}
		grants[i].AllowedPath = np
	}
	tx, err := s.roleAccess.BeginImmediate()
	if err != nil {
		return err
	}
	defer tx.Rollback() // 已提交后调用是 no-op
	// 清旧授权, 灌新授权(全量覆盖, 事务内)
	old, err := s.roleAccess.ListByRoleTx(tx, roleID)
	if err != nil {
		return err
	}
	for _, a := range old {
		if err := s.roleAccess.RevokeTx(tx, a.RoleID, a.ShareID); err != nil {
			return err
		}
	}
	// 第二个循环同样用索引迭代(读归一化后的值; 副本读取无害, 但保持同构防手滑)
	for i := range grants {
		g := &grants[i]
		cr, cw := g.CanRead, g.CanWrite
		if cw && !cr {
			cr = true // 写蕴含读
		}
		ap := g.AllowedPath
		if ap == "" {
			ap = "/" // 兜底归一化(前面已 Normalize, 这里防零值漏网)
		}
		if err := s.roleAccess.GrantTx(tx, roleID, g.ShareID, cr, cw, ap, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// RoleShares 返回角色的共享授权列表。
func (s *RBACService) RoleShares(roleID string) ([]model.RoleShareAccess, error) {
	return s.roleAccess.ListByRole(roleID)
}

// ---------- 用户-角色绑定(admin only) ----------

// AssignRole 给用户绑角色。
func (s *RBACService) AssignRole(userID, roleID string) error {
	if _, err := s.roles.GetByID(roleID); err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return ErrRoleNotFound
		}
		return err
	}
	return s.userRoles.Assign(userID, roleID, time.Now().UTC().Format(time.RFC3339Nano))
}

// UnassignRole 解绑。保护: 不能摘掉系统中最后一个 admin(防锁死无人能管理)。
// 2026-12-11 review P1: "查 count → 删记录"包 BEGIN IMMEDIATE 事务 —
// 消除 TOCTOU: 两个并发 unassign 不再都看到 count=2 然后双双通过检查,
// IMMEDIATE 让第二个事务等第一个提交后重新数 count, 最后一个 admin 永远删不掉。
func (s *RBACService) UnassignRole(userID, roleID string) error {
	rl, err := s.roles.GetByID(roleID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return ErrRoleNotFound
		}
		return err
	}
	if rl.Name != model.AdminRoleName {
		return s.userRoles.Unassign(userID, roleID)
	}
	tx, err := s.userRoles.BeginImmediate()
	if err != nil {
		return err
	}
	defer tx.Rollback() // 已提交/已回滚后再调用是 no-op
	n, err := s.userRoles.CountUsersWithRoleTx(tx, roleID)
	if err != nil {
		return err
	}
	if n <= 1 {
		return ErrLastAdmin
	}
	if err := s.userRoles.UnassignTx(tx, userID, roleID); err != nil {
		return err
	}
	return tx.Commit()
}