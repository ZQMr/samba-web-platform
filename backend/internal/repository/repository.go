// Package repository 数据访问层。只做 SQL, 不含业务规则。
package repository

import (
	"database/sql"
	"errors"
	"time"

	"github.com/lang/samba-web-platform/backend/internal/model"
)

var ErrNotFound = errors.New("not found")

func fmtTime(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }
func parseTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

// ---------- User ----------

type UserRepo struct{ db *sql.DB }

func NewUserRepo(db *sql.DB) *UserRepo { return &UserRepo{db: db} }

func (r *UserRepo) Create(u *model.User) error {
	_, err := r.db.Exec(`INSERT INTO users(id,username,display_name,password_hash,auth_source,status,must_change_password,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?)`,
		u.ID, u.Username, u.DisplayName, u.PasswordHash, u.AuthSource, u.Status,
		b2i(u.MustChangePassword), fmtTime(u.CreatedAt), fmtTime(u.UpdatedAt))
	return err
}

func (r *UserRepo) GetByUsername(username string) (*model.User, error) {
	row := r.db.QueryRow(`SELECT id,username,display_name,password_hash,auth_source,status,must_change_password,created_at,updated_at
		FROM users WHERE username=?`, username)
	return scanUser(row)
}

func (r *UserRepo) GetByID(id string) (*model.User, error) {
	row := r.db.QueryRow(`SELECT id,username,display_name,password_hash,auth_source,status,must_change_password,created_at,updated_at
		FROM users WHERE id=?`, id)
	return scanUser(row)
}

// List 返回全部用户(RBAC 管理接口用, 2026-12-11)。按用户名排序。
func (r *UserRepo) List() ([]model.User, error) {
	rows, err := r.db.Query(`SELECT id,username,display_name,password_hash,auth_source,status,must_change_password,created_at,updated_at
		FROM users ORDER BY username`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.User
	for rows.Next() {
		var u model.User
		var mcp int
		var created, updated string
		if err := rows.Scan(&u.ID, &u.Username, &u.DisplayName, &u.PasswordHash, &u.AuthSource, &u.Status,
			&mcp, &created, &updated); err != nil {
			return nil, err
		}
		u.MustChangePassword = i2b(mcp)
		u.CreatedAt, u.UpdatedAt = parseTime(created), parseTime(updated)
		out = append(out, u)
	}
	return out, rows.Err()
}

// UpdatePassword 重置密码 hash 并刷新 updated_at(2026-12-11 RBAC 管理接口用)。
// mustChangePassword 直接落列: 管理员重置/用户自改密都传 false(清标记);
// initdb 初始账号经 Create 落 true。
func (r *UserRepo) UpdatePassword(id, passwordHash string, updatedAt time.Time, mustChangePassword bool) error {
	res, err := r.db.Exec(`UPDATE users SET password_hash=?, must_change_password=?, updated_at=? WHERE id=?`,
		passwordHash, b2i(mustChangePassword), fmtTime(updatedAt), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

type rowScanner interface{ Scan(...any) error }

func scanUser(s rowScanner) (*model.User, error) {
	var u model.User
	var mcp int
	var created, updated string
	err := s.Scan(&u.ID, &u.Username, &u.DisplayName, &u.PasswordHash, &u.AuthSource, &u.Status,
		&mcp, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	u.MustChangePassword = i2b(mcp)
	u.CreatedAt, u.UpdatedAt = parseTime(created), parseTime(updated)
	return &u, nil
}

// ---------- Session ----------

type SessionRepo struct{ db *sql.DB }

func NewSessionRepo(db *sql.DB) *SessionRepo { return &SessionRepo{db: db} }

func (r *SessionRepo) Create(s *model.Session) error {
	_, err := r.db.Exec(`INSERT INTO sessions(id,user_id,ip,user_agent,created_at,expires_at)
		VALUES(?,?,?,?,?,?)`,
		s.ID, s.UserID, s.IP, s.UserAgent, fmtTime(s.CreatedAt), fmtTime(s.ExpiresAt))
	return err
}

func (r *SessionRepo) Get(id string) (*model.Session, error) {
	var s model.Session
	var created, expires string
	// D4 修复(2026-12-09): JOIN users 回填 username。
	// 选 join 而非加列的理由: sessions 表加列需要 migration 且历史行仍为空,
	// join 零 schema 变更、重启后重载会话 username 立即恢复; users.username
	// 有 UNIQUE 约束, LEFT JOIN 不改变行数, 用户被删时 username 为空串(可接受)。
	err := r.db.QueryRow(`SELECT s.id,s.user_id,s.ip,s.user_agent,s.created_at,s.expires_at,COALESCE(u.username,'')
		FROM sessions s LEFT JOIN users u ON u.id=s.user_id WHERE s.id=?`, id).
		Scan(&s.ID, &s.UserID, &s.IP, &s.UserAgent, &created, &expires, &s.Username)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	s.CreatedAt, s.ExpiresAt = parseTime(created), parseTime(expires)
	return &s, nil
}

func (r *SessionRepo) Delete(id string) error {
	_, err := r.db.Exec(`DELETE FROM sessions WHERE id=?`, id)
	return err
}

func (r *SessionRepo) DeleteByUser(userID string) error {
	_, err := r.db.Exec(`DELETE FROM sessions WHERE user_id=?`, userID)
	return err
}

// PurgeExpired 清理过期会话(启动时+定期)。
func (r *SessionRepo) PurgeExpired(now time.Time) (int64, error) {
	res, err := r.db.Exec(`DELETE FROM sessions WHERE expires_at < ?`, fmtTime(now))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ---------- Share ----------

type ShareRepo struct{ db *sql.DB }

func NewShareRepo(db *sql.DB) *ShareRepo { return &ShareRepo{db: db} }

func (r *ShareRepo) Upsert(s *model.Share) error {
	_, err := r.db.Exec(`INSERT INTO shares(share_id,name,samba_share,mount_point,read_only,description,status,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?)
		ON CONFLICT(share_id) DO UPDATE SET
			name=excluded.name, samba_share=excluded.samba_share, mount_point=excluded.mount_point,
			read_only=excluded.read_only, description=excluded.description,
			status=excluded.status, updated_at=excluded.updated_at`,
		s.ShareID, s.Name, s.SambaShare, s.MountPoint, b2i(s.ReadOnly), s.Description, s.Status,
		fmtTime(s.CreatedAt), fmtTime(s.UpdatedAt))
	return err
}

func (r *ShareRepo) ListActive() ([]model.Share, error) {
	rows, err := r.db.Query(`SELECT share_id,name,samba_share,mount_point,read_only,description,status,created_at,updated_at
		FROM shares WHERE status='active' ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Share
	for rows.Next() {
		var s model.Share
		var ro int
		var created, updated string
		if err := rows.Scan(&s.ShareID, &s.Name, &s.SambaShare, &s.MountPoint, &ro, &s.Description, &s.Status, &created, &updated); err != nil {
			return nil, err
		}
		s.ReadOnly = i2b(ro)
		s.CreatedAt, s.UpdatedAt = parseTime(created), parseTime(updated)
		out = append(out, s)
	}
	return out, rows.Err()
}

// GetByID 按 share_id 单条查询(2026-12-09 review 修复: 替代 ListActive 全表扫+线性找)。
// 不过滤 status: 调用方(FileService/UploadService)拿到共享后自行判断业务语义,
// 与旧版 ShareRepoAdapter 行为一致(旧版从 ListActive 找, 但 GetByID 语义上
// 应能取到任意状态的共享 — inactive 共享的上传会话仍需解析挂载点)。
func (r *ShareRepo) GetByID(shareID string) (*model.Share, error) {
	var s model.Share
	var ro int
	var created, updated string
	err := r.db.QueryRow(`SELECT share_id,name,samba_share,mount_point,read_only,description,status,created_at,updated_at
		FROM shares WHERE share_id=?`, shareID).
		Scan(&s.ShareID, &s.Name, &s.SambaShare, &s.MountPoint, &ro, &s.Description, &s.Status, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	s.ReadOnly = i2b(ro)
	s.CreatedAt, s.UpdatedAt = parseTime(created), parseTime(updated)
	return &s, nil
}

// ---------- ShareAccess ----------

type AccessRepo struct{ db *sql.DB }

func NewAccessRepo(db *sql.DB) *AccessRepo { return &AccessRepo{db: db} }

func (r *AccessRepo) ListByUser(userID string) ([]model.ShareAccess, error) {
	rows, err := r.db.Query(`SELECT user_id,share_id,can_read,can_write,synced_at
		FROM user_share_access WHERE user_id=? AND can_read=1`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.ShareAccess
	for rows.Next() {
		var a model.ShareAccess
		var cr, cw int
		var synced string
		if err := rows.Scan(&a.UserID, &a.ShareID, &cr, &cw, &synced); err != nil {
			return nil, err
		}
		a.CanRead, a.CanWrite = i2b(cr), i2b(cw)
		a.SyncedAt = parseTime(synced)
		out = append(out, a)
	}
	return out, rows.Err()
}

func (r *AccessRepo) Grant(a *model.ShareAccess) error {
	_, err := r.db.Exec(`INSERT INTO user_share_access(user_id,share_id,can_read,can_write,synced_at)
		VALUES(?,?,?,?,?)
		ON CONFLICT(user_id,share_id) DO UPDATE SET
			can_read=excluded.can_read, can_write=excluded.can_write, synced_at=excluded.synced_at`,
		a.UserID, a.ShareID, b2i(a.CanRead), b2i(a.CanWrite), fmtTime(a.SyncedAt))
	return err
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}
func i2b(i int) bool { return i != 0 }