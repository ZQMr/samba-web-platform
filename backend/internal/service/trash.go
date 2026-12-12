// trash.go — 回收站服务(Soft Delete, 2026-12-12)。
//
// 设计(老大拍板方案):
//   - 删除 = os.Rename(原绝对路径 → <挂载点>/.trash/<唯一名>), 同一 CIFS
//     挂载点内原子重命名, 绝不跨盘拷贝(0 耗时);
//   - .trash 是共享根下的隐藏目录, ListDir 强制过滤用户不可见;
//   - DB 表 trash_items 记录 original_path/trash_rel/删除者/时间/大小;
//   - 可见性: 只有删除者本人或 admin 角色能看到并操作自己的回收项;
//   - 恢复前校验: ①对原路径仍持有写权限(RBAC+allowed_path) ②原路径未被占用;
//   - 彻底删除: fsafe.ResolvePath 锁定在 .trash 内才允许 os.RemoveAll。
package service

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/lang/samba-web-platform/backend/internal/fsafe"
	"github.com/lang/samba-web-platform/backend/internal/model"
)

// b2i 布尔 → INTEGER(与 repository.b2i 同语义; service 包内独立一份避免跨包导出)。
func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// fmtTime/parseTime 时间序列化(与 repository 层同格式: RFC3339Nano UTC)。
func fmtTime(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }
func parseTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

// TrashDirName 每个共享挂载点根下的隐藏回收站目录名(ListDir 同步过滤)。
const TrashDirName = ".trash"

// ErrTrashItemNotFound 回收站记录不存在(或无权查看, 统一 404 防探测)。
var ErrTrashItemNotFound = errors.New("trash item not found")

// ErrTrashTargetOccupied 恢复时原路径已被新文件占用 → 409。
var ErrTrashTargetOccupied = errors.New("restore target path already occupied")

// TrashAdminChecker admin 判定接口(*RBACService.IsAdmin 实现)。
type TrashAdminChecker interface {
	IsAdmin(userID string) bool
}

// TrashItem 回收站条目(service 层 API 输出结构; DB 内部结构见 model.TrashItem)。
type TrashItem struct {
	ID           string    `json:"id"`
	ShareID      string    `json:"share_id"`
	OriginalPath string    `json:"original_path"`
	DeletedAt    time.Time `json:"deleted_at"`
	Size         int64     `json:"size"`
	IsDir        bool      `json:"is_dir"`
}

// TrashService 回收站服务。DB 直连模式与 UploadService 一致。
type TrashService struct {
	db         *sql.DB
	shareRepo  ShareGetter
	accessRepo AccessChecker
	adminChecker TrashAdminChecker
	retention  time.Duration // 自动清理阈值(默认 30 天)
	mu         map[string]*sync.Mutex // per-share 锁(与写操作同粒度, 防 rename/恢复竞态)
	muGuard    sync.Mutex
}

// NewTrashService 创建回收站服务。retention<=0 时取默认 30 天。
func NewTrashService(db *sql.DB, shareRepo ShareGetter, accessRepo AccessChecker, adminChecker TrashAdminChecker, retention time.Duration) *TrashService {
	if retention <= 0 {
		retention = 30 * 24 * time.Hour
	}
	return &TrashService{db: db, shareRepo: shareRepo, accessRepo: accessRepo, adminChecker: adminChecker, retention: retention, mu: map[string]*sync.Mutex{}}
}

// lock 取 per-share 互斥锁。
func (s *TrashService) lock(shareID string) *sync.Mutex {
	s.muGuard.Lock()
	defer s.muGuard.Unlock()
	m, ok := s.mu[shareID]
	if !ok {
		m = &sync.Mutex{}
		s.mu[shareID] = m
	}
	return m
}

// trashRoot 返回共享挂载点下的 .trash 绝对路径(不创建)。
func trashRoot(mountPoint string) string {
	return filepath.Join(mountPoint, TrashDirName)
}

// ensureTrashDir 确保 .trash 目录存在(MkdirAll 幂等; CIFS 上已验证可建)。
func ensureTrashDir(mountPoint string) (string, error) {
	root := trashRoot(mountPoint)
	if err := os.MkdirAll(root, 0755); err != nil {
		if isPermissionErr(err) {
			return "", fmt.Errorf("%w: mkdir .trash: %v", ErrPermission, err)
		}
		return "", fmt.Errorf("mkdir .trash: %w", err)
	}
	return root, nil
}

// uniqueTrashName 生成回收站内唯一名: <原名>.<YYYYmmdd_HHMMSS>_<6hex随机>。
// 同名冲突概率压到忽略不计; 仍冲突时循环重试(Lstat O_EXCL 语义靠 rename 前检查)。
func uniqueTrashName(base string, now time.Time) string {
	buf := make([]byte, 3)
	_, _ = rand.Read(buf)
	return fmt.Sprintf("%s.%s_%s", base, now.Format("20060102_150405"), hex.EncodeToString(buf))
}

// TrashSoftDelete 把 userPath 移入 .trash 并落 DB 记录。
// 由 WriteService.Delete 调用(权限/confirm/uploadGuard 已在外层校验)。
// 返回新记录 ID。调用方必须持有 per-share 锁。
func (s *TrashService) TrashSoftDelete(userID, shareID, userPath string, mountPoint string, isDir bool, size int64) (string, error) {
	trashRootPath, err := ensureTrashDir(mountPoint)
	if err != nil {
		return "", err
	}
	// 源路径安全解析(父链逐级校验, 与 Delete 同规则)
	parent, name, err := fsafe.ResolveWritePath(mountPoint, userPath)
	if err != nil {
		return "", err
	}
	src := filepath.Join(parent, name)

	now := time.Now().UTC()
	id := uuid.New().String()
	// 唯一名 + rename 前存在性复查(锁内, 双保险)
	trashRel := uniqueTrashName(name, now)
	dst := filepath.Join(trashRootPath, trashRel)
	for i := 0; i < 5; i++ {
		if _, err := os.Lstat(dst); errors.Is(err, os.ErrNotExist) {
			break
		} else if err == nil {
			trashRel = uniqueTrashName(name, now.Add(time.Duration(i+1)*time.Second))
			dst = filepath.Join(trashRootPath, trashRel)
			continue
		}
		if i == 4 {
			return "", fmt.Errorf("trash name collision: %w", err)
		}
	}
	if err := os.Rename(src, dst); err != nil {
		if isPermissionErr(err) {
			return "", fmt.Errorf("%w: trash rename: %v", ErrPermission, err)
		}
		return "", fmt.Errorf("trash rename: %w", err)
	}
	cleanPath := strings.TrimPrefix(filepath.Clean(userPath), "/")
	if _, err := s.db.Exec(`INSERT INTO trash_items(id,share_id,original_path,trash_rel,deleted_by_user_id,deleted_at,size,is_dir)
		VALUES(?,?,?,?,?,?,?,?)`,
		id, shareID, cleanPath, trashRel, userID, fmtTime(now), size, b2i(isDir)); err != nil {
		// DB 落记录失败: 尽力回滚(把文件移回去), 移不回也保留 .trash 实体防数据丢失
		if rerr := os.Rename(dst, src); rerr != nil {
			return "", fmt.Errorf("insert trash record: %w (rollback rename also failed: %v)", err, rerr)
		}
		return "", fmt.Errorf("insert trash record: %w", err)
	}
	return id, nil
}

// ListTrash 列出用户可见的回收站条目: 本人删除的 + admin 看全部。
func (s *TrashService) ListTrash(userID string) ([]TrashItem, error) {
	query := `SELECT id,share_id,original_path,deleted_at,size,is_dir FROM trash_items WHERE deleted_by_user_id=? ORDER BY deleted_at DESC`
	args := []any{userID}
	if s.adminChecker != nil && s.adminChecker.IsAdmin(userID) {
		query = `SELECT id,share_id,original_path,deleted_at,size,is_dir FROM trash_items ORDER BY deleted_at DESC`
		args = nil
	}
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TrashItem
	for rows.Next() {
		var it TrashItem
		var deletedAt string
		var isDir int
		if err := rows.Scan(&it.ID, &it.ShareID, &it.OriginalPath, &deletedAt, &it.Size, &isDir); err != nil {
			return nil, err
		}
		it.IsDir = isDir == 1
		it.DeletedAt = parseTime(deletedAt)
		out = append(out, it)
	}
	return out, rows.Err()
}

// loadTrashItem 取回收站记录并做可见性校验(本人或 admin; 否则统一 404 防探测)。
func (s *TrashService) loadTrashItem(userID, itemID string) (*model.TrashItem, bool, error) {
	row := s.db.QueryRow(`SELECT id,share_id,original_path,trash_rel,deleted_by_user_id,deleted_at,size,is_dir
		FROM trash_items WHERE id=?`, itemID)
	it, err := scanTrashItem(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, false, nil
		}
		return nil, false, err
	}
	if it.DeletedByUserID != userID && !(s.adminChecker != nil && s.adminChecker.IsAdmin(userID)) {
		return nil, false, nil // 越权: 与不存在同样对待(404, 不泄露记录存在性)
	}
	return it, true, nil
}

// Restore 恢复回收项到原路径。
// 校验链: ①可见性(本人/admin) ②对原路径仍持有写权限(RBAC+allowed_path, fail-closed)
// ③.trash 内实体存在 ④原路径未被占用(占用 → ErrTrashTargetOccupied 409)。
func (s *TrashService) Restore(userID, itemID string) (*model.Share, error) {
	it, ok, err := s.loadTrashItem(userID, itemID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrTrashItemNotFound
	}
	share, err := s.shareRepo.GetByID(it.ShareID)
	if err != nil {
		return nil, fmt.Errorf("get share: %w", err)
	}
	m := s.lock(it.ShareID)
	m.Lock()
	defer m.Unlock()

	// 权限复查: 撤权/ACL 收窄后不允许恢复回去(fail-closed)
	okWrite, err := s.accessRepo.CanWrite(userID, it.ShareID, it.OriginalPath)
	if err != nil {
		return nil, fmt.Errorf("check access: %w", err)
	}
	if !okWrite {
		return nil, ErrForbidden
	}
	// .trash 内实体必须还在(被人手动清了 → 记录作废)
	trashAbs, err := fsafe.ResolvePath(trashRoot(share.MountPoint), it.TrashRel)
	if err != nil || !withinTrash(share.MountPoint, trashAbs) {
		return nil, ErrTrashItemNotFound
	}
	if _, err := os.Lstat(trashAbs); err != nil {
		return nil, ErrTrashItemNotFound
	}
	// 原路径父链必须存在且安全
	parent, name, err := fsafe.ResolveWritePath(share.MountPoint, it.OriginalPath)
	if err != nil {
		return nil, err
	}
	dst := filepath.Join(parent, name)
	// 原路径已被占用 → 409(不静默覆盖)
	if _, err := os.Lstat(dst); err == nil {
		return nil, ErrTrashTargetOccupied
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("lstat restore target: %w", err)
	}
	if err := os.Rename(trashAbs, dst); err != nil {
		if isPermissionErr(err) {
			return nil, fmt.Errorf("%w: restore rename: %v", ErrPermission, err)
		}
		return nil, fmt.Errorf("restore rename: %w", err)
	}
	if _, err := s.db.Exec(`DELETE FROM trash_items WHERE id=?`, it.ID); err != nil {
		// 文件已移回但记录删不掉: 记日志级别的事实返回错误, 由运维对账
		return nil, fmt.Errorf("delete trash record after restore: %w", err)
	}
	return share, nil
}

// Purge 彻底删除回收项: fsafe.ResolvePath 锁定 .trash 内才允许 RemoveAll。
// 可见性校验同 Restore(本人或 admin)。恢复权限不要求(彻底删除是清理动作)。
func (s *TrashService) Purge(userID, itemID string) error {
	it, ok, err := s.loadTrashItem(userID, itemID)
	if err != nil {
		return err
	}
	if !ok {
		return ErrTrashItemNotFound
	}
	share, err := s.shareRepo.GetByID(it.ShareID)
	if err != nil {
		return fmt.Errorf("get share: %w", err)
	}
	m := s.lock(it.ShareID)
	m.Lock()
	defer m.Unlock()

	trashAbs, err := fsafe.ResolvePath(trashRoot(share.MountPoint), it.TrashRel)
	if err != nil {
		return ErrTrashItemNotFound
	}
	// 铁律: RemoveAll 只允许作用于 .trash 目录内(防构造路径删错物理盘)
	if !withinTrash(share.MountPoint, trashAbs) {
		return ErrTrashItemNotFound
	}
	if _, err := os.Lstat(trashAbs); err == nil {
		if it.IsDir {
			err = os.RemoveAll(trashAbs)
		} else {
			err = os.Remove(trashAbs)
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			if isPermissionErr(err) {
				return fmt.Errorf("%w: purge: %v", ErrPermission, err)
			}
			return fmt.Errorf("purge: %w", err)
		}
	}
	if _, err := s.db.Exec(`DELETE FROM trash_items WHERE id=?`, it.ID); err != nil {
		return fmt.Errorf("delete trash record: %w", err)
	}
	return nil
}

// PurgeExpired 自动清理: deleted_at 早于 now-retention 的记录物理删除
// (启动时 + 每日定时跑, 防爆盘)。返回清理条数。
func (s *TrashService) PurgeExpired() (int, error) {
	cutoff := time.Now().UTC().Add(-s.retention)
	rows, err := s.db.Query(`SELECT id,share_id,trash_rel,is_dir FROM trash_items WHERE deleted_at < ?`, fmtTime(cutoff))
	if err != nil {
		return 0, err
	}
	type expired struct{ id, shareID, rel string; isDir bool }
	var items []expired
	for rows.Next() {
		var e expired
		if err := rows.Scan(&e.id, &e.shareID, &e.rel, &e.isDir); err != nil {
			rows.Close()
			return 0, err
		}
		items = append(items, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	n := 0
	for _, e := range items {
		share, err := s.shareRepo.GetByID(e.shareID)
		if err == nil {
			m := s.lock(e.shareID)
			m.Lock()
			trashAbs, rerr := fsafe.ResolvePath(trashRoot(share.MountPoint), e.rel)
			if rerr == nil && withinTrash(share.MountPoint, trashAbs) {
				if _, serr := os.Lstat(trashAbs); serr == nil {
					if e.isDir {
						_ = os.RemoveAll(trashAbs)
					} else {
						_ = os.Remove(trashAbs)
					}
				}
			}
			m.Unlock()
		}
		// 共享已下线/路径异常也删记录(文件留给运维对账), 防记录无限堆积
		if _, err := s.db.Exec(`DELETE FROM trash_items WHERE id=?`, e.id); err == nil {
			n++
		}
	}
	return n, nil
}

// withinTrash 检查解析后绝对路径是否严格位于 <mount>/.trash 内。
func withinTrash(mountPoint, absPath string) bool {
	rel, err := filepath.Rel(filepath.Clean(mountPoint), absPath)
	if err != nil {
		return false
	}
	return rel == TrashDirName || strings.HasPrefix(rel, TrashDirName+string(os.PathSeparator))
}

// scanTrashItem 从 *sql.Row 扫描回收站记录(与 model.TrashItem 分离: DB 层带
// trash_rel/删除者字段, API 层不输出这两列之外的内部细节)。
func scanTrashItem(row *sql.Row) (*model.TrashItem, error) {
	var it model.TrashItem
	var deletedAt string
	var isDir int
	err := row.Scan(&it.ID, &it.ShareID, &it.OriginalPath, &it.TrashRel,
		&it.DeletedByUserID, &deletedAt, &it.Size, &isDir)
	if err != nil {
		return nil, err
	}
	it.IsDir = isDir == 1
	it.DeletedAt = parseTime(deletedAt)
	return &it, nil
}