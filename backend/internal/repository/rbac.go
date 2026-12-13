// rbac.go — RBAC 数据访问层(2026-12-11 新增)。
// 权限链: User → user_roles → roles → role_share_access → shares。
// fail-closed: 任何一环缺失/出错都返回"无权限", 绝不放行。
package repository

import (
	"context"
	"database/sql"
	"errors"

	"github.com/lang/samba-web-platform/backend/internal/model"
	"github.com/lang/samba-web-platform/backend/internal/util"
)

// ---------- 事务支持(2026-12-11 review P1/P2) ----------

// beginImmediate 开一个立即持有写锁的事务。
// go-sqlite3 对 BeginTx(ctx, nil) 默认发 "BEGIN IMMEDIATE"(见其 driver 实现),
// 并发事务第二个会等待写锁(_busy_timeout=5s 内重试)而非交错执行 —
// "检查+删除"(最后一个 admin)/"清空+写入"(授权覆盖)由此获得原子性。
func beginImmediate(db *sql.DB) (*sql.Tx, error) {
	return db.BeginTx(context.Background(), nil)
}

// ---------- Role ----------

type RoleRepo struct{ db *sql.DB }

func NewRoleRepo(db *sql.DB) *RoleRepo { return &RoleRepo{db: db} }

func (r *RoleRepo) Create(role *model.Role) error {
	_, err := r.db.Exec(`INSERT INTO roles(id,name,display_name,description,is_builtin,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?)`,
		role.ID, role.Name, role.DisplayName, role.Description, util.B2I(role.IsBuiltin),
		util.FmtTime(role.CreatedAt), util.FmtTime(role.UpdatedAt))
	return err
}

func (r *RoleRepo) GetByID(id string) (*model.Role, error) {
	row := r.db.QueryRow(`SELECT id,name,display_name,description,is_builtin,created_at,updated_at
		FROM roles WHERE id=?`, id)
	return scanRole(row)
}

func (r *RoleRepo) GetByName(name string) (*model.Role, error) {
	row := r.db.QueryRow(`SELECT id,name,display_name,description,is_builtin,created_at,updated_at
		FROM roles WHERE name=?`, name)
	return scanRole(row)
}

func (r *RoleRepo) List() ([]model.Role, error) {
	rows, err := r.db.Query(`SELECT id,name,display_name,description,is_builtin,created_at,updated_at
		FROM roles ORDER BY is_builtin DESC, name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Role
	for rows.Next() {
		rl, err := scanRowsRole(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rl)
	}
	return out, rows.Err()
}

// UpdateMeta 改名/改描述。is_builtin 不允许通过本方法修改(保留角色保护在 service 层强制)。
func (r *RoleRepo) UpdateMeta(id, name, displayName, description string, updatedAt string) error {
	_, err := r.db.Exec(`UPDATE roles SET name=?, display_name=?, description=?, updated_at=? WHERE id=?`,
		name, displayName, description, updatedAt, id)
	return err
}

func (r *RoleRepo) Delete(id string) error {
	_, err := r.db.Exec(`DELETE FROM roles WHERE id=?`, id)
	return err
}

// DeleteTx 事务内删除角色(级联清理由 service 层编排, 2026-12-11 review P2)。
func (r *RoleRepo) DeleteTx(tx *sql.Tx, id string) error {
	_, err := tx.Exec(`DELETE FROM roles WHERE id=?`, id)
	return err
}

type rowScannerRole interface{ Scan(...any) error }

func scanRole(s rowScannerRole) (*model.Role, error) {
	var rl model.Role
	var builtin int
	var created, updated string
	err := s.Scan(&rl.ID, &rl.Name, &rl.DisplayName, &rl.Description, &builtin, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	rl.IsBuiltin = i2b(builtin)
	rl.CreatedAt, rl.UpdatedAt = util.ParseTime(created), util.ParseTime(updated)
	return &rl, nil
}

// scanRowsRole 与 scanRole 同构, 供 *sql.Rows 使用(避免接口装箱)。
func scanRowsRole(rows interface {
	Scan(...any) error
}) (model.Role, error) {
	var rl model.Role
	var builtin int
	var created, updated string
	if err := rows.Scan(&rl.ID, &rl.Name, &rl.DisplayName, &rl.Description, &builtin, &created, &updated); err != nil {
		return rl, err
	}
	rl.IsBuiltin = i2b(builtin)
	rl.CreatedAt, rl.UpdatedAt = util.ParseTime(created), util.ParseTime(updated)
	return rl, nil
}

// ---------- RoleShareAccess ----------

type RoleAccessRepo struct{ db *sql.DB }

func NewRoleAccessRepo(db *sql.DB) *RoleAccessRepo { return &RoleAccessRepo{db: db} }

// BeginImmediate 见 UserRoleRepo.BeginImmediate(授权覆盖事务用, P2)。
func (r *RoleAccessRepo) BeginImmediate() (*sql.Tx, error) { return beginImmediate(r.db) }

// Grant 幂等授予角色对共享的读写权限(可带目录级 ACL)。
func (r *RoleAccessRepo) Grant(roleID, shareID string, canRead, canWrite bool, allowedPath, updatedAt string) error {
	_, err := r.db.Exec(`INSERT INTO role_share_access(role_id,share_id,can_read,can_write,allowed_path,updated_at)
		VALUES(?,?,?,?,?,?)
		ON CONFLICT(role_id,share_id) DO UPDATE SET
			can_read=excluded.can_read, can_write=excluded.can_write,
			allowed_path=excluded.allowed_path, updated_at=excluded.updated_at`,
		roleID, shareID, util.B2I(canRead), util.B2I(canWrite), allowedPath, updatedAt)
	return err
}

// GrantTx 事务内授予(全量覆盖的事务成员, 2026-12-11 review P2)。
func (r *RoleAccessRepo) GrantTx(tx *sql.Tx, roleID, shareID string, canRead, canWrite bool, allowedPath, updatedAt string) error {
	_, err := tx.Exec(`INSERT INTO role_share_access(role_id,share_id,can_read,can_write,allowed_path,updated_at)
		VALUES(?,?,?,?,?,?)
		ON CONFLICT(role_id,share_id) DO UPDATE SET
			can_read=excluded.can_read, can_write=excluded.can_write,
			allowed_path=excluded.allowed_path, updated_at=excluded.updated_at`,
		roleID, shareID, util.B2I(canRead), util.B2I(canWrite), allowedPath, updatedAt)
	return err
}

// Revoke 移除角色对共享的授权。
func (r *RoleAccessRepo) Revoke(roleID, shareID string) error {
	_, err := r.db.Exec(`DELETE FROM role_share_access WHERE role_id=? AND share_id=?`, roleID, shareID)
	return err
}

// RevokeTx 事务内移除(级联删角色/全量覆盖的事务成员, P2)。
func (r *RoleAccessRepo) RevokeTx(tx *sql.Tx, roleID, shareID string) error {
	_, err := tx.Exec(`DELETE FROM role_share_access WHERE role_id=? AND share_id=?`, roleID, shareID)
	return err
}

// ListByRole 返回角色的全部共享授权。
func (r *RoleAccessRepo) ListByRole(roleID string) ([]model.RoleShareAccess, error) {
	return listRoleAccess(r.db.Query, roleID)
}

// ListByRoleTx 事务内列出角色授权(全量覆盖前先读旧授权, P2)。
func (r *RoleAccessRepo) ListByRoleTx(tx *sql.Tx, roleID string) ([]model.RoleShareAccess, error) {
	return listRoleAccess(tx.Query, roleID)
}

// listRoleAccess ListByRole/ListByRoleTx 的公共实现(queryer = *sql.DB 或 *sql.Tx)。
// allowed_path 用 COALESCE 兜底: 老库升级窗口内(列已加但行未刷)也不会扫出 NULL。
func listRoleAccess(query func(string, ...any) (*sql.Rows, error), roleID string) ([]model.RoleShareAccess, error) {
	rows, err := query(`SELECT role_id,share_id,can_read,can_write,COALESCE(allowed_path,'/'),updated_at
		FROM role_share_access WHERE role_id=?`, roleID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.RoleShareAccess
	for rows.Next() {
		var a model.RoleShareAccess
		var cr, cw int
		var upd string
		if err := rows.Scan(&a.RoleID, &a.ShareID, &cr, &cw, &a.AllowedPath, &upd); err != nil {
			return nil, err
		}
		a.CanRead, a.CanWrite = i2b(cr), i2b(cw)
		a.UpdatedAt = util.ParseTime(upd)
		out = append(out, a)
	}
	return out, rows.Err()
}

// ---------- UserRole ----------

type UserRoleRepo struct{ db *sql.DB }

func NewUserRoleRepo(db *sql.DB) *UserRoleRepo { return &UserRoleRepo{db: db} }

// BeginImmediate 开 BEGIN IMMEDIATE 事务(立即拿写锁)。
// 2026-12-11 review P1/P2: "查 count → 删记录"(最后一个 admin 保护)/
// "清空+写入"(授权覆盖)必须原子时用它 — 并发事务第二个等待写锁而非交错。
func (r *UserRoleRepo) BeginImmediate() (*sql.Tx, error) { return beginImmediate(r.db) }

// Assign 幂等绑定用户与角色。
func (r *UserRoleRepo) Assign(userID, roleID, grantedAt string) error {
	_, err := r.db.Exec(`INSERT INTO user_roles(user_id,role_id,granted_at) VALUES(?,?,?)
		ON CONFLICT(user_id,role_id) DO NOTHING`, userID, roleID, grantedAt)
	return err
}

// Unassign 解绑。保留 admin 角色的保护在 service 层强制(最后一个 admin 不可被摘)。
func (r *UserRoleRepo) Unassign(userID, roleID string) error {
	_, err := r.db.Exec(`DELETE FROM user_roles WHERE user_id=? AND role_id=?`, userID, roleID)
	return err
}

// UnassignTx 事务内解绑(P1 最后一个 admin 保护 / P2 级联删角色的事务成员)。
func (r *UserRoleRepo) UnassignTx(tx *sql.Tx, userID, roleID string) error {
	_, err := tx.Exec(`DELETE FROM user_roles WHERE user_id=? AND role_id=?`, userID, roleID)
	return err
}

// ListRolesByUser 返回用户的全部角色(fail-closed: 查询出错向上传播, 调用方按无角色处理)。
func (r *UserRoleRepo) ListRolesByUser(userID string) ([]model.Role, error) {
	rows, err := r.db.Query(`SELECT r.id,r.name,r.display_name,r.description,r.is_builtin,r.created_at,r.updated_at
		FROM user_roles ur JOIN roles r ON r.id=ur.role_id
		WHERE ur.user_id=? ORDER BY r.is_builtin DESC, r.name`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Role
	for rows.Next() {
		rl, err := scanRowsRole(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rl)
	}
	return out, rows.Err()
}

// CountUsersWithRole 统计持有某角色的用户数(保护"最后一个 admin"用)。
func (r *UserRoleRepo) CountUsersWithRole(roleID string) (int, error) {
	var n int
	err := r.db.QueryRow(`SELECT COUNT(*) FROM user_roles WHERE role_id=?`, roleID).Scan(&n)
	return n, err
}

// CountUsersWithRoleTx 事务内计数(P1: 必须在 BEGIN IMMEDIATE 之后数,
// 否则两个并发 unassign 都看到 count=2 → TOCTOU 删光 admin)。
func (r *UserRoleRepo) CountUsersWithRoleTx(tx *sql.Tx, roleID string) (int, error) {
	var n int
	err := tx.QueryRow(`SELECT COUNT(*) FROM user_roles WHERE role_id=?`, roleID).Scan(&n)
	return n, err
}

// ListUserIDsByRole 返回持有某角色的全部用户 ID(级联清理会话用)。
func (r *UserRoleRepo) ListUserIDsByRole(roleID string) ([]string, error) {
	rows, err := r.db.Query(`SELECT user_id FROM user_roles WHERE role_id=?`, roleID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// ListUserIDsByRoleTx 事务内列出(P2 级联删角色的事务成员)。
func (r *UserRoleRepo) ListUserIDsByRoleTx(tx *sql.Tx, roleID string) ([]string, error) {
	rows, err := tx.Query(`SELECT user_id FROM user_roles WHERE role_id=?`, roleID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}