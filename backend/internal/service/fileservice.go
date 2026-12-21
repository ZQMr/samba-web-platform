package service

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/lang/samba-web-platform/backend/internal/fsafe"
	"github.com/lang/samba-web-platform/backend/internal/model"
	"github.com/lang/samba-web-platform/backend/internal/operator"
)

// FileEntry 目录列表中的一项。
// ModTime 为指针(2026-12-22 目录修改时间修复): ListDir 对目录/符号链接跳过
// e.Info()(省 CIFS N+1 网络往返), 这些条目 ModTime 保持 nil → JSON 序列化为
// null, 前端显示 "—"; 普通文件填真实 mtime。绝不再把零值 time.Time{} 序列化
// 成 0001-01-01T00:00:00Z(会被前端格式化成 "1/01/01 08:05")。
type FileEntry struct {
	Name    string     `json:"name"`
	Size    int64      `json:"size"`
	ModTime *time.Time `json:"mod_time"`
	IsDir   bool       `json:"is_dir"`
}

// DirListing 目录列表响应。
type DirListing struct {
	ShareID   string           `json:"share_id"`
	Path      string           `json:"path"` // 用户请求的相对路径(回显)
	Entries   []FileEntry      `json:"entries"`
	DiskUsage *model.DiskUsage `json:"disk_usage,omitempty"` // 挂载点容量(离线时省略)
}

// FileService 文件操作服务。
type FileService struct {
	shareRepo interface {
		GetByID(shareID string) (*model.Share, error)
	}
	accessRepo interface {
		CanRead(userID, shareID, userPath string) (bool, error)
	}
	// mounter 容量探测(带超时+TTL缓存+singleflight)。2026-12-09 review 修复:
	// 此前 ListDir 内裸调 unix.Statfs, CIFS 僵死时 statfs hang 在内核态,
	// 整个浏览请求跟着卡死。现在统一走 Mounter.Usage(3s 超时, 绝不裸调)。
	mounter *operator.Mounter
	// uploadGuard 阶段3: 检查目标路径是否有活跃上传(有则下载/写操作 409)。
	// 接口化避免 service 包内循环依赖; nil 时不检查(测试环境)。
	uploadGuard func(shareID, userPath string) bool
	// aclResolver 目录级 ACL 解析器(2026-12-11): ListDir 过滤未授权兄弟条目。
	// nil = 不过滤(整盘授权语义)。
	aclResolver aclFilter
}

// SetUploadGuard 注入上传中路径检查(阶段3)。
func (s *FileService) SetUploadGuard(g func(shareID, userPath string) bool) {
	s.uploadGuard = g
}

// NewFileService 创建文件服务。mounter 传 nil 时容量字段省略(测试环境)。
func NewFileService(shareRepo interface {
	GetByID(shareID string) (*model.Share, error)
}, accessRepo interface {
	CanRead(userID, shareID, userPath string) (bool, error)
}, mounter *operator.Mounter) *FileService {
	return &FileService{shareRepo: shareRepo, accessRepo: accessRepo, mounter: mounter}
}

// aclFilter ACLResolver 实现(可选注入): ListDir 按目录级 ACL 过滤条目。
// nil 时不过滤(整盘授权语义, 与旧行为一致)。
type aclFilter interface {
	UserACLs(userID, shareID string) ([]string, error)
}

// SetACLResolver 注入目录级 ACL 解析器(生产由 main.go 挂 RBACService)。
func (s *FileService) SetACLResolver(r aclFilter) { s.aclResolver = r }

// joinRel 拼接当前目录相对路径与条目名, 返回 Clean 过的共享内相对路径。
// 仅用于 ACL 比对(不碰文件系统); userPath 为空时结果即条目名本身。
func joinRel(userPath, name string) string {
	t := strings.TrimSpace(userPath)
	if t == "" || t == "/" || t == "." {
		return path.Clean(name)
	}
	return path.Clean(t + "/" + name)
}

// entryVisible 条目相对路径 entryRel 是否落在任一授权根的子树内。
// roots 为空 = 整盘授权(全部可见)。边界判定复用 fsafe.WithinACL
// (Clean + "/" 分隔符严格比对, 防同名前缀 /MUSICS 混进 /MUSIC)。
func entryVisible(roots []string, entryRel string) bool {
	if len(roots) == 0 {
		return true
	}
	for _, r := range roots {
		if fsafe.WithinACL(r, entryRel) {
			return true
		}
	}
	return false
}

// ListDir 列出共享内某目录的内容。
// userID 用于权限校验; shareID 共享 ID; userPath 用户提供的相对路径。
// 目录级 ACL(2026-12-11): CanRead 按 (share, userPath) 解析 — 授权前缀
// 不覆盖 userPath 直接 ErrForbidden(403); 列目录时再按 ACL 根过滤条目,
// 未授权的兄弟目录对用户不可见(体验方案=隐藏而非置灰, 防目录名探测)。
func (s *FileService) ListDir(userID, shareID, userPath string) (*DirListing, error) {
	// 1. 权限校验: 用户对该共享的该路径有读权限(RBAC + 目录级 ACL, fail-closed)
	ok, err := s.accessRepo.CanRead(userID, shareID, userPath)
	if err != nil {
		return nil, fmt.Errorf("check access: %w", err)
	}
	if !ok {
		return nil, ErrForbidden
	}

	// 2. 取共享元数据(含挂载点)
	share, err := s.shareRepo.GetByID(shareID)
	if err != nil {
		return nil, fmt.Errorf("get share: %w", err)
	}

	// 3. 路径安全解析
	absPath, err := fsafe.ResolvePath(share.MountPoint, userPath)
	if err != nil {
		return nil, err
	}
	// Soft Delete(2026-12-12): 直接访问 .trash 目录本身 → 404(与不存在同语义,
	// fail-closed; 列表过滤只挡条目渲染, 这里挡"点名进回收站")。
	if filepath.Clean(userPath) == TrashDirName || strings.Trim(filepath.Clean(userPath), "/") == TrashDirName {
		return nil, ErrNotFound
	}

	// 4. 读目录
	entries, err := os.ReadDir(absPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, ErrNotFound
		}
		// 修复(2026-12-09 问题三): path 指向文件而非目录时 ReadDir 报 ENOTDIR,
		// 此前落 default → 500 internal error(前端点进文件即炸)。降级 400。
		if errors.Is(err, syscall.ENOTDIR) {
			return nil, ErrIsDir
		}
		// 修复(2026-12-09 幽灵目录500): 底层 CIFS 权限拒绝(EACCES/EPERM)降级 403。
		// 典型场景: 目录属主是其他 uid(如 admin9 的 0700 目录), Web 账号(uid 1001)读不进去,
		// 此前落 default → 500 internal error。
		if isPermissionErr(err) {
			return nil, fmt.Errorf("%w: read dir: %v", ErrPermission, err)
		}
		return nil, fmt.Errorf("read dir: %w", err)
	}

	listing := &DirListing{
		ShareID: shareID,
		Path:    userPath,
		Entries: make([]FileEntry, 0, len(entries)),
	}
	// 目录级 ACL(2026-12-11): 取用户在 (share, userPath) 处的授权根集合。
	// roots == nil → 整盘授权(不过滤); roots 非空 → 只展示落在任一授权子树内
	// 的条目(未授权兄弟目录隐藏 — 不置灰, 防目录名探测)。
	// fail-closed: ACL 解析出错按"无授权"处理(列表为空, 宁可少看不越权)。
	var roots []string
	if s.aclResolver != nil {
		roots, err = s.aclResolver.UserACLs(userID, shareID)
		if err != nil {
			return nil, fmt.Errorf("resolve acls: %w", err)
		}
	}
	for _, e := range entries {
		// 阶段3: 过滤上传合并用的隐藏临时文件(..swp-tmp- 前缀),
		// 用户永远看不到半成品(DESISIONS H/Q2)
		if strings.HasPrefix(e.Name(), "..swp-tmp-") {
			continue
		}
		// Soft Delete(2026-12-12): 回收站目录强制不可见 — 用户浏览时绝对
		// 看不到 .trash(前端隐藏只是 UX, 这里才是强制拦截点)。
		// 直接访问 path=.trash 同样拒绝(fail-closed, 与 ..swp-tmp- 临时文件同语义)。
		if e.Name() == TrashDirName {
			continue
		}
		// 目录级 ACL 条目过滤: entryRel = userPath 拼条目名(Clean 过的相对路径)。
		if len(roots) > 0 && !entryVisible(roots, joinRel(userPath, e.Name())) {
			continue
		}
		entry := FileEntry{
			Name:  e.Name(),
			IsDir: e.IsDir(),
		}
		if !e.IsDir() && e.Type()&fs.ModeSymlink == 0 {
			// 仅普通文件补 Size/ModTime(目录/符号链接跳过, 省 CIFS N+1 网络往返)。
			// 目录/链接的 ModTime 保持 nil → JSON null(前端显示 —); 普通文件 Info
			// 失败(权限等)也不致命: ModTime 留 nil、Size 留 0, 继续列出该条目。
			if info, err := e.Info(); err == nil {
				mt := info.ModTime()
				entry.Size = info.Size()
				entry.ModTime = &mt
			}
		}
		listing.Entries = append(listing.Entries, entry)
	}

	// 5. 排序: 目录优先, 然后按名称
	sort.Slice(listing.Entries, func(i, j int) bool {
		if listing.Entries[i].IsDir != listing.Entries[j].IsDir {
			return listing.Entries[i].IsDir
		}
		return strings.ToLower(listing.Entries[i].Name) < strings.ToLower(listing.Entries[j].Name)
	})

	// 6. 容量信息(上传前空间校验用); 探测失败不阻断列表, 字段省略。
	// 2026-12-09 review 修复: 走 Mounter.Usage(带 3s 超时+TTL 缓存+singleflight),
	// 绝不裸调 statfs — CIFS 僵死时裸 statfs 会 hang 死整个浏览请求。
	if s.mounter != nil {
		listing.DiskUsage = s.mounter.Usage(context.Background(), *share)
	}

	return listing, nil
}

// ResolveDownload 解析下载路径, 返回绝对路径和共享元数据。
// 权限校验 + 路径安全 + 文件存在性检查 + 上传中拦截。
// 路径解析核心与 ResolveDownloadToken 共用 resolveDownloadCore,
// 两条通道安全校验完全一致。
// 目录级 ACL(2026-12-11): CanRead 按 (share, userPath) 解析 —
// 授权前缀不覆盖目标路径 → ErrForbidden(403)。
func (s *FileService) ResolveDownload(userID, shareID, userPath string) (*model.Share, string, error) {
	// 1. 权限校验(RBAC + 目录级 ACL, fail-closed)
	ok, err := s.accessRepo.CanRead(userID, shareID, userPath)
	if err != nil {
		return nil, "", fmt.Errorf("check access: %w", err)
	}
	if !ok {
		return nil, "", ErrForbidden
	}

	// 2. 取共享元数据
	share, err := s.shareRepo.GetByID(shareID)
	if err != nil {
		return nil, "", fmt.Errorf("get share: %w", err)
	}

	// 3-6. 路径安全+存在性+临时文件+上传中拦截(公共核心)
	return s.resolveDownloadCore(share, shareID, userPath)
}

// ResolveDownloadToken 解析 token 通道的下载路径(2026-12-11 新增)。
// 与 ResolveDownload 的唯一区别: 跳过用户级 CanRead 校验 —
// stream token 签发时已做过完整的用户权限+路径校验(见 handler/streamToken),
// 本地播放器场景没有用户上下文可查。
// 其余安全校验一项不少: fsafe.ResolvePath 防穿越/符号链接逃逸、
// 存在性、目录拒绝、..swp-tmp- 临时文件拦截、上传中拦截。
// userPath 来自 token payload, 但仍完整走 fsafe.ResolvePath —
// 不信任任何输入。与 ResolveDownload 共用 resolveDownloadCore。
func (s *FileService) ResolveDownloadToken(shareID, userPath string) (*model.Share, string, error) {
	share, err := s.shareRepo.GetByID(shareID)
	if err != nil {
		return nil, "", fmt.Errorf("get share: %w", err)
	}
	return s.resolveDownloadCore(share, shareID, userPath)
}

// resolveDownloadCore 下载路径解析的公共核心: fsafe 防穿越 + 存在性 +
// 目录拒绝 + 临时文件拦截 + 上传中拦截。ResolveDownload 与
// ResolveDownloadToken 共用, 保证两条通道安全校验完全一致。
func (s *FileService) resolveDownloadCore(share *model.Share, shareID, userPath string) (*model.Share, string, error) {
	// 1. 路径安全解析(严格复用 fsafe.ResolvePath, 防穿越)
	absPath, err := fsafe.ResolvePath(share.MountPoint, userPath)
	if err != nil {
		return nil, "", err
	}

	// 2. 文件存在性 + 类型检查
	info, err := os.Stat(absPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, "", ErrNotFound
		}
		// 修复(2026-12-09 幽灵目录500): Stat 遇 EACCES/EPERM 降级 403, 不再 500。
		if isPermissionErr(err) {
			return nil, "", fmt.Errorf("%w: stat file: %v", ErrPermission, err)
		}
		return nil, "", fmt.Errorf("stat file: %w", err)
	}
	if info.IsDir() {
		return nil, "", ErrIsDir
	}

	// Soft Delete(2026-12-12): 下载目标落在 .trash 内 → 404(回收站实体不是
	// 用户资产, 不许借 download/stream-token 通道偷读; 与 ..swp-tmp- 同语义)。
	if hasTrashComponent(share.MountPoint, absPath) {
		return nil, "", fmt.Errorf("%w: %q", ErrNotFound, userPath)
	}

	// 3. ..swp-tmp- 合并临时文件不可下载(与 ResolveDownload 同规则)
	if hasTmpComponent(share.MountPoint, absPath) || strings.HasPrefix(filepath.Base(userPath), tmpPrefix) {
		return nil, "", fmt.Errorf("%w: %q", ErrTmpFile, userPath)
	}

	// 4. 活跃上传中的路径 → 409
	if s.uploadGuard != nil && s.uploadGuard(shareID, userPath) {
		return nil, "", ErrUploadInProgress
	}

	return share, absPath, nil
}

// hasTmpComponent 检查解析后路径相对共享根的每一级组件是否命中 ..swp-tmp- 前缀。
func hasTmpComponent(mountPoint, absPath string) bool {
	rel, err := filepath.Rel(mountPoint, absPath)
	if err != nil {
		return false
	}
	for _, comp := range strings.Split(filepath.Clean(rel), "/") {
		if comp == "." || comp == ".." {
			continue
		}
		if strings.HasPrefix(comp, tmpPrefix) {
			return true
		}
	}
	return false
}

// hasTrashComponent 检查解析后路径是否落在 .trash 目录内(下载通道拦截用)。
func hasTrashComponent(mountPoint, absPath string) bool {
	rel, err := filepath.Rel(filepath.Clean(mountPoint), absPath)
	if err != nil {
		return false
	}
	return rel == TrashDirName || strings.HasPrefix(rel, TrashDirName+string(os.PathSeparator))
}

// 错误定义
var (
	ErrForbidden = errors.New("forbidden")
	ErrNotFound  = errors.New("not found")
	ErrIsDir     = errors.New("path is a directory")
	// ErrTmpFile D2 修复(2026-12-09): 下载目标命中 ..swp-tmp- 合并临时名前缀。
	// handler 映射为 404(与浏览过滤语义一致: 用户永远看不到上传中间态,
	// 也不借 409/403 泄露"该临时文件存在")。
	ErrTmpFile = errors.New("upload temp file")
)

// ShareRepoAdapter 适配 ShareRepo 到 FileService 需要的接口。
// 2026-12-09 review 修复(全表扫): 旧版 GetByID 每次 ListActive() 全表拉一遍
// 再线性找。现在 ShareRepo 提供 GetByID 单条查询(WHERE share_id=?, 主键索引)。
type ShareRepoAdapter struct {
	Repo interface {
		GetByID(shareID string) (*model.Share, error)
	}
}

// GetByID 按 ID 取共享(单条查询)。
func (a *ShareRepoAdapter) GetByID(shareID string) (*model.Share, error) {
	return a.Repo.GetByID(shareID)
}

// AccessChecker 兼容别名已移除(writeservice.go 保留正式接口定义, 防重复声明)。

// AccessRepoAdapter 适配 AccessRepo 到 FileService 需要的接口。
// RBAC 改造(2026-12-11): 权限解析改走 User→Role→RoleShareAccess→Share 链,
// 由 RBACResolver 注入; 旧的用户级 user_share_access 表已废弃(fail-closed:
// resolver 为 nil 或查询出错一律拒绝)。
type AccessRepoAdapter struct {
	Resolver RBACResolver
}

// RBACResolver RBAC 权限解析接口(*RBACService 实现)。
// fail-closed 契约: 实现必须保证"出错=无权限", 绝不把错误当放行。
// 目录级 ACL(2026-12-11): userPath 参与解析 — 授权的 allowed_path
// 不覆盖 userPath 时视为无权限(403), 不再只看共享级开关。
type RBACResolver interface {
	ResolveUserAccess(userID, shareID, userPath string) (canRead, canWrite bool, err error)
}

// CanRead 检查用户对该共享的该路径是否有读权限(RBAC 角色链 + 目录级 ACL)。
func (a *AccessRepoAdapter) CanRead(userID, shareID, userPath string) (bool, error) {
	if a.Resolver == nil {
		return false, nil // fail-closed
	}
	cr, _, err := a.Resolver.ResolveUserAccess(userID, shareID, userPath)
	if err != nil {
		return false, nil // fail-closed: DB 出错按无权限处理(不泄露内部错误)
	}
	return cr, nil
}

// CanWrite 检查用户对该共享的该路径是否有写权限(RBAC 角色链 + 目录级 ACL)。
func (a *AccessRepoAdapter) CanWrite(userID, shareID, userPath string) (bool, error) {
	if a.Resolver == nil {
		return false, nil // fail-closed
	}
	_, cw, err := a.Resolver.ResolveUserAccess(userID, shareID, userPath)
	if err != nil {
		return false, nil // fail-closed
	}
	return cw, nil
}

// Ensure filepath import used
var _ = filepath.Join