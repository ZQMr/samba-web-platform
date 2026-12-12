// writeservice.go — 写操作服务(阶段 2b): mkdir / rename / delete。
//
// 并发策略(定死, 见 DESISIONS 补充):
//   进程内 per-share 互斥锁(sync.Mutex map)串行化所有写操作 — MVP 单机单进程,
//   锁粒度到共享级足够; 多副本部署时换分布式锁(预留)。
//   冲突不靠锁等待解决, 靠"操作前状态检查 + 原子 syscall":
//   - mkdir: os.Mkdir 本身 O_EXCL 语义, 已存在返回 ErrExist → 409;
//   - rename: 先 Lstat 源(不存在→404)和目标(存在→409), 再 os.Rename;
//     锁内检查+执行原子完成, 两个并发 rename 同一文件必有一个看到目标已存在→409;
//   - delete: Lstat 后 os.Remove, 目录非空时 Remove 自然失败(ENOTEMPTY)→409。
//   文件系统层 syscall 是最终裁判, 应用层检查只为给出准确错误码。
//
// 删除语义(定死):
//   - 删文件: DELETE ?path=...&confirm=1
//   - 删空目录: 同上, 目录非空 → 409 directory not empty(不静默递归)
//   - 递归删目录: 必须显式 ?recursive=1&confirm=1, 缺一返回 400
//   - confirm=1 是后端强制的二次确认字段(前端弹窗确认后带上), 防脚本误删
package service

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"

	"github.com/lang/samba-web-platform/backend/internal/fsafe"
	"github.com/lang/samba-web-platform/backend/internal/model"
)

// WriteService 写操作服务。
type WriteService struct {
	shareRepo  ShareGetter
	accessRepo AccessChecker
	mu         map[string]*sync.Mutex // per-share 写锁
	muGuard    sync.Mutex
	// uploadGuard 阶段3: 目标路径有活跃上传时写操作 409(防上传合并与写操作竞态)。
	uploadGuard func(shareID, userPath string) bool
	// trash 回收站服务(2026-12-12 Soft Delete): nil = 旧行为物理删除(测试环境兜底)。
	trash *TrashService
}

// SetTrash 注入回收站服务(生产由 main.go 挂 TrashService; Delete 改软删除)。
func (s *WriteService) SetTrash(t *TrashService) { s.trash = t }

// SetUploadGuard 注入上传中路径检查(阶段3)。
func (s *WriteService) SetUploadGuard(g func(shareID, userPath string) bool) {
	s.uploadGuard = g
}

// ShareGetter / AccessChecker 接口定义在 fileservice.go(RBAC 改造后
// AccessChecker 底层走角色链, 签名不变)。
type ShareGetter interface {
	GetByID(shareID string) (*model.Share, error)
}

// AccessChecker 写操作权限检查接口(实现: AccessRepoAdapter → RBACResolver)。
// 目录级 ACL(2026-12-11): userPath 参与解析 — 只给 /MUSIC 写权限的角色
// 对盘内其他路径的写操作一律拒绝。
type AccessChecker interface {
	CanWrite(userID, shareID, userPath string) (bool, error)
}

// NewWriteService 创建写服务。
func NewWriteService(shareRepo ShareGetter, accessRepo AccessChecker) *WriteService {
	return &WriteService{shareRepo: shareRepo, accessRepo: accessRepo, mu: map[string]*sync.Mutex{}}
}

// lock 取 per-share 写锁。
func (s *WriteService) lock(shareID string) *sync.Mutex {
	s.muGuard.Lock()
	defer s.muGuard.Unlock()
	m, ok := s.mu[shareID]
	if !ok {
		m = &sync.Mutex{}
		s.mu[shareID] = m
	}
	return m
}

// 写操作错误(供 handler 映射状态码)。
var (
	ErrExist         = errors.New("already exists")          // → 409
	ErrDirNotEmpty   = errors.New("directory not empty")     // → 409
	ErrConfirmNeeded = errors.New("explicit confirm required") // → 400
	ErrSourceMissing = errors.New("source not found")        // → 404
	// ErrPermission 底层文件系统拒绝(EACCES/EPERM)。2026-12-09 终极实锤修复:
	// 真实共享 CIFS 挂载下 root 属主文件删除被拒, 此前落 default → 500。
	// 现在统一映射 403, 前端展示"没有写入/删除权限"。
	ErrPermission = errors.New("permission denied")          // → 403
)

// Mkdir 在共享内新建目录。parent+name 由 ResolveWritePath 保证安全。
// 目录级 ACL(2026-12-11): 目标路径必须落在授权子树内, 否则 ErrForbidden。
func (s *WriteService) Mkdir(userID, shareID, userPath string) error {
	share, err := s.checkWriteAccess(userID, shareID, userPath)
	if err != nil {
		return err
	}
	parent, name, err := fsafe.ResolveWritePath(share.MountPoint, userPath)
	if err != nil {
		return err
	}
	// 阶段3: 目标路径(或其父链)有活跃上传 → 409
	if s.uploadGuard != nil && s.uploadGuard(shareID, userPath) {
		return ErrUploadInProgress
	}

	m := s.lock(shareID)
	m.Lock()
	defer m.Unlock()

	if err := os.Mkdir(filepath.Join(parent, name), 0755); err != nil {
		if errors.Is(err, os.ErrExist) {
			return ErrExist
		}
		if isPermissionErr(err) {
			return fmt.Errorf("%w: mkdir: %v", ErrPermission, err)
		}
		return fmt.Errorf("mkdir: %w", err)
	}
	return nil
}

// Rename 重命名/移动(同共享内)。oldPath → newPath 都过写路径校验。
// 目录级 ACL: 源与目标都必须落在授权子树内(防把文件搬出授权区/搬进来)。
func (s *WriteService) Rename(userID, shareID, oldPath, newPath string) error {
	share, err := s.checkWriteAccess(userID, shareID, oldPath)
	if err != nil {
		return err
	}
	if _, err := s.checkWriteAccess(userID, shareID, newPath); err != nil {
		return err
	}
	srcParent, srcName, err := fsafe.ResolveWritePath(share.MountPoint, oldPath)
	if err != nil {
		return err
	}
	dstParent, dstName, err := fsafe.ResolveWritePath(share.MountPoint, newPath)
	if err != nil {
		return err
	}
	// 阶段3: 源或目标路径有活跃上传 → 409
	if s.uploadGuard != nil && (s.uploadGuard(shareID, oldPath) || s.uploadGuard(shareID, newPath)) {
		return ErrUploadInProgress
	}

	m := s.lock(shareID)
	m.Lock()
	defer m.Unlock()

	src := filepath.Join(srcParent, srcName)
	dst := filepath.Join(dstParent, dstName)

	// 源必须存在(用 Lstat: 符号链接本身也算存在, 操作作用于链接)
	if _, err := os.Lstat(src); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrSourceMissing
		}
		return fmt.Errorf("lstat source: %w", err)
	}
	// 目标已存在 → 409(不静默覆盖; MVP 不做 force)
	if _, err := os.Lstat(dst); err == nil {
		return ErrExist
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("lstat target: %w", err)
	}
	// 跨文件系统防御: src/dst 都已验证在 shareRoot 内, 同挂载点内 rename 原子
	if err := os.Rename(src, dst); err != nil {
		if errors.Is(err, os.ErrExist) {
			return ErrExist
		}
		if isPermissionErr(err) {
			return fmt.Errorf("%w: rename: %v", ErrPermission, err)
		}
		return fmt.Errorf("rename: %w", err)
	}
	return nil
}

// Delete 删除文件或空目录。recursive=true 时递归删目录。
// confirm 必须为 true(后端强制二次确认)。
// 目录级 ACL: 目标路径必须落在授权子树内。
func (s *WriteService) Delete(userID, shareID, userPath string, recursive, confirm bool) error {
	share, err := s.checkWriteAccess(userID, shareID, userPath)
	if err != nil {
		return err
	}
	if !confirm {
		return ErrConfirmNeeded
	}
	parent, name, err := fsafe.ResolveWritePath(share.MountPoint, userPath)
	if err != nil {
		return err
	}
	// 阶段3: 目标路径有活跃上传 → 409(防删掉正在合并落盘的文件)
	if s.uploadGuard != nil && s.uploadGuard(shareID, userPath) {
		return ErrUploadInProgress
	}

	m := s.lock(shareID)
	m.Lock()
	defer m.Unlock()

	target := filepath.Join(parent, name)
	fi, err := os.Lstat(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrSourceMissing
		}
		return fmt.Errorf("lstat: %w", err)
	}

	if fi.IsDir() {
		if !recursive {
			// 空目录检查: ReadDir 第一个元素即可判空
			entries, err := os.ReadDir(target)
			if err != nil {
				// 修复(2026-12-09 幽灵目录500): 判空 ReadDir 遇 EACCES/EPERM 降级 403。
				if isPermissionErr(err) {
					return fmt.Errorf("%w: readdir: %v", ErrPermission, err)
				}
				return fmt.Errorf("readdir: %w", err)
			}
			if len(entries) > 0 {
				return ErrDirNotEmpty
			}
		}
		// Soft Delete(2026-12-12): 注入 TrashService 时移入 .trash(同挂载点原子
		// rename, 0 拷贝), DB 落记录; 未注入(测试环境)保持旧物理删除行为。
		if s.trash != nil {
			if _, err := s.trash.TrashSoftDelete(userID, shareID, userPath, share.MountPoint, true, 0); err != nil {
				return err
			}
			return nil
		}
		if err := os.RemoveAll(target); err != nil {
			if isPermissionErr(err) {
				return fmt.Errorf("%w: remove dir: %v", ErrPermission, err)
			}
			return fmt.Errorf("remove dir: %w", err)
		}
		return nil
	}

	// Soft Delete(2026-12-12): 文件/符号链接同样移入 .trash
	if s.trash != nil {
		if _, err := s.trash.TrashSoftDelete(userID, shareID, userPath, share.MountPoint, false, fi.Size()); err != nil {
			return err
		}
		return nil
	}

	// 文件(或符号链接): 直接删
	if err := os.Remove(target); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrSourceMissing
		}
		if isPermissionErr(err) {
			return fmt.Errorf("%w: remove: %v", ErrPermission, err)
		}
		return fmt.Errorf("remove: %w", err)
	}
	return nil
}

// isPermissionErr 判断错误链是否含 EACCES/EPERM(CIFS/SMB 权限拒绝的两种 errno)。
func isPermissionErr(err error) bool {
	return errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPERM)
}

// checkWriteAccess 权限校验 + 共享元数据。
// 目录级 ACL(2026-12-11): userPath 参与 CanWrite 解析 — 只给 /MUSIC
// 写权限的角色对盘内其他路径一律 ErrForbidden(fail-closed)。
func (s *WriteService) checkWriteAccess(userID, shareID, userPath string) (*model.Share, error) {
	ok, err := s.accessRepo.CanWrite(userID, shareID, userPath)
	if err != nil {
		return nil, fmt.Errorf("check access: %w", err)
	}
	if !ok {
		return nil, ErrForbidden
	}
	share, err := s.shareRepo.GetByID(shareID)
	if err != nil {
		return nil, fmt.Errorf("get share: %w", err)
	}
	return share, nil
}