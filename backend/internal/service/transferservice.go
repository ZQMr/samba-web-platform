// transferservice.go — 跨目录/跨共享的移动与复制(2026-12-16)。
//
// 设计(老大派单 12-16):
//   - 同共享移动/重命名: os.Rename 同步返回(同 CIFS 挂载点内原子、零拷贝),
//     复用 WriteService.Rename 的安全链(锁/校验/错误映射), 不落任务表;
//   - 复制(同共享或跨共享)与跨共享移动: transfer_tasks 异步任务,
//     POST 返回 task id, 前端轮询 GET /api/transfers/{id};
//   - 文件流式 io.Copy(严禁整文件读入内存), 目标先写隐藏临时名
//     ..swp-tmp-<taskID前8位>-<原名>, 校验大小一致后原子 rename 到最终名;
//     用户永远看不到半成品; 失败清理全部临时产物, 源保持完整;
//   - 跨共享移动: 目标完整落盘并校验后才删源; 删除失败 → 任务 failed,
//     源保留 + 报错(绝不丢数据);
//   - 目录递归: filepath.WalkDir 深度优先, 逐文件同上; 护栏 = 最大深度
//     (MaxTransferDepth)+最大文件数/总大小预扫描上限(MaxTransferFiles/
//     MaxTransferTotalSize, 超限 400 拒绝, 防把 CIFS 拖死);
//   - 防自嵌: 目标是源目录本身或其子目录 → 400 拒绝;
//   - 权限: 源读(复制)/ 源写+删(移动)与目标写, 全部走 RBAC+目录级 ACL
//     (CanRead/CanWrite 带 userPath, fail-closed); 路径解析一律
//     fsafe.ResolveWritePath(防穿越/符号链接逃逸/父链校验);
//   - 目标父目录必须存在且是目录(不隐式 mkdir -p);
//   - 目标同名已存在 → 409(不静默覆盖, 含运行期逐文件冲突)。
package service

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/lang/samba-web-platform/backend/internal/fsafe"
	"github.com/lang/samba-web-platform/backend/internal/model"
	"github.com/lang/samba-web-platform/backend/internal/util"
)

// 传输相关错误(handler 映射状态码)。
var (
	ErrTransferSelfNest     = errors.New("cannot move or copy a directory into itself") // → 400
	ErrTransferTooDeep      = errors.New("directory exceeds transfer depth limit")      // → 400
	ErrTransferTooBig       = errors.New("transfer exceeds size/file limit")            // → 400
	ErrDstParentMissing     = errors.New("target parent directory missing")             // → 400
	ErrDstIsFile            = errors.New("target parent is not a directory")            // → 400
	ErrTransferTaskNotFound = errors.New("transfer task not found")                     // → 404
	ErrCrossShare           = errors.New("cross-share operation requires async task")   // → 分流信号
	ErrBadName              = errors.New("invalid target name")                         // → 400
)

// 护栏常量(防 CIFS 拖死; 超限明确拒绝而不是慢慢磨)。
const (
	// MaxTransferDepth 目录递归最大深度(相对源根)。
	MaxTransferDepth = 32
	// MaxTransferFiles 单次任务最多搬运的文件数(目录递归)。
	MaxTransferFiles = 20000
	// MaxTransferTotalSize 单任务最大搬运总字节数(预扫描)。
	MaxTransferTotalSize = int64(2) * 1024 * 1024 * 1024 * 1024 // 2TB
	// transferTmpPrefix 目标侧隐藏临时名前缀(与上传 ..swp-tmp- 同前缀,
	// 浏览/下载 API 的过滤与 404 语义自动生效)。
	transferTmpPrefix = "..swp-tmp-"
	// transferIOBuf 流式复制缓冲(1MB)。
	transferIOBuf = 1024 * 1024
	// maxConcurrentTransfers 并发任务上限(防 CIFS 拖死)。
	maxConcurrentTransfers = 4
)

// TransferTask 异步传输任务(API 输出 + DB 行)。
type TransferTask struct {
	ID           string `json:"id"`
	Mode         string `json:"mode"` // copy | move
	SrcShareID   string `json:"src_share_id"`
	SrcPath      string `json:"src_path"`
	DstShareID   string `json:"dst_share_id"`
	DstPath      string `json:"dst_path"` // 目标父目录(""=目标共享根)
	Name         string `json:"name"`
	IsDir        bool   `json:"is_dir"`
	State        string `json:"state"` // running | completed | failed
	BytesDone    int64  `json:"bytes_done"`
	BytesTotal   int64  `json:"bytes_total"`
	EntriesDone  int64  `json:"entries_done"`
	EntriesTotal int64  `json:"entries_total"`
	Error        string `json:"error,omitempty"`
	CreatedAt    string `json:"created_at"`
	UpdatedAt    string `json:"updated_at"`
	FinishedAt   string `json:"finished_at,omitempty"`
}

// TransferAuditor 异步任务终态审计接口(main.go 接 *audit.Logger;
// 与 MergeAuditor 同构: 后台 goroutine 无 http.Request)。
type TransferAuditor interface {
	LogTransferEvent(userID, action, resource, detail string, ok bool)
}

// ReadChecker 源读取权限接口(AccessRepoAdapter.CanRead 满足)。
type ReadChecker interface {
	CanRead(userID, shareID, userPath string) (bool, error)
}

// TransferService 移动/复制服务。
type TransferService struct {
	db         *sql.DB
	shareRepo  ShareGetter
	writeCheck AccessChecker // CanWrite(目标写/移动源写删)
	readCheck  ReadChecker   // CanRead(复制源/移动源读)
	uploadGuard func(shareID, userPath string) bool // 活跃上传互斥(复用 uploads 语义)
	auditor    TransferAuditor
	logger     *slog.Logger
	mu         map[string]*sync.Mutex // per-task 进度锁
	muG        sync.Mutex
	activeG    sync.Mutex
	active     int // 正在跑的任务数
}

// NewTransferService 创建移动/复制服务。db 传 nil 时异步任务不可用。
func NewTransferService(db *sql.DB, shareRepo ShareGetter, writeCheck AccessChecker, readCheck ReadChecker, guard func(shareID, userPath string) bool, logger *slog.Logger) *TransferService {
	return &TransferService{
		db: db, shareRepo: shareRepo, writeCheck: writeCheck, readCheck: readCheck,
		uploadGuard: guard, logger: logger, mu: map[string]*sync.Mutex{},
	}
}

// SetTransferAuditor 注入终态审计。
func (s *TransferService) SetTransferAuditor(a TransferAuditor) { s.auditor = a }

// taskLock 取 per-task 进度锁。
func (s *TransferService) taskLock(id string) *sync.Mutex {
	s.muG.Lock()
	defer s.muG.Unlock()
	m, ok := s.mu[id]
	if !ok {
		m = &sync.Mutex{}
		s.mu[id] = m
	}
	return m
}

// ---- 权限与路径校验(全部 fail-closed) ----

// checkSrcRead 源可读校验(复制源; 移动源也先读后删)。
func (s *TransferService) checkSrcRead(userID, shareID, srcPath string) (*model.Share, error) {
	ok, err := s.readCheck.CanRead(userID, shareID, srcPath)
	if err != nil {
		return nil, fmt.Errorf("check src read: %w", err)
	}
	if !ok {
		return nil, ErrForbidden
	}
	sh, err := s.shareRepo.GetByID(shareID)
	if err != nil {
		return nil, fmt.Errorf("get src share: %w", err)
	}
	return sh, nil
}

// checkSrcWrite 移动源的写/删权限校验(删除即写操作语义)。
func (s *TransferService) checkSrcWrite(userID, shareID, srcPath string) (*model.Share, error) {
	ok, err := s.writeCheck.CanWrite(userID, shareID, srcPath)
	if err != nil {
		return nil, fmt.Errorf("check src write: %w", err)
	}
	if !ok {
		return nil, ErrForbidden
	}
	sh, err := s.shareRepo.GetByID(shareID)
	if err != nil {
		return nil, fmt.Errorf("get src share: %w", err)
	}
	return sh, nil
}

// checkDstWrite 目标父目录写权限校验(目录级 ACL 参与)。
func (s *TransferService) checkDstWrite(userID, shareID, dstDir string) (*model.Share, error) {
	ok, err := s.writeCheck.CanWrite(userID, shareID, dstDir)
	if err != nil {
		return nil, fmt.Errorf("check dst write: %w", err)
	}
	if !ok {
		return nil, ErrForbidden
	}
	sh, err := s.shareRepo.GetByID(shareID)
	if err != nil {
		return nil, fmt.Errorf("get dst share: %w", err)
	}
	return sh, nil
}

// resolveDst 解析目标绝对路径(父目录+最终名): fsafe.ResolveWritePath
// 防穿越/符号链接逃逸; 父目录必须存在且是目录(不隐式 mkdir -p)。
func (s *TransferService) resolveDst(mountPoint, dstDir, name string) (string, error) {
	if name == "" || name == "." || name == ".." || name == "/" {
		return "", fsafe.ErrEmptyPath
	}
	if strings.ContainsRune(name, '/') || strings.ContainsRune(name, '\\') || strings.ContainsRune(name, 0) {
		return "", ErrBadName
	}
	dstRel := strings.Trim(dstDir, "/")
	rel := name
	if dstRel != "" {
		rel = dstRel + "/" + name
	}
	parent, finalName, err := fsafe.ResolveWritePath(mountPoint, rel)
	if err != nil {
		return "", err
	}
	if finalName != name {
		return "", ErrBadName
	}
	// 父目录必须真实存在且是目录(不隐式创建)
	pi, err := os.Lstat(parent)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", ErrDstParentMissing
		}
		return "", err
	}
	if !pi.IsDir() {
		return "", ErrDstIsFile
	}
	return filepath.Join(parent, finalName), nil
}

// ---- 同共享移动(同步, os.Rename) ----

// SyncMove 同共享移动/重命名: 复用 WriteService.Rename 全安全链
// (per-share 锁 + uploadGuard + 404/409 检查 + 原子 rename + 回收站无关)。
// 同共享场景的防自嵌(目标是源本身/子目录)由调用方 handler 先行字符串级
// 拦截(不查文件系统, 纯相对路径比较), 这里只管跨共享分流与名称合法性。
// dstShareID 必须与 srcShareID 相同, 否则返回 ErrCrossShare(调用方分流)。
func (s *TransferService) SyncMove(ws *WriteService, userID, srcShareID, srcPath, dstShareID, dstDir, name string) error {
	if srcShareID != dstShareID {
		return ErrCrossShare
	}
	if name == "" || name == "." || name == ".." || name == "/" {
		return fsafe.ErrEmptyPath
	}
	if strings.ContainsRune(name, '/') || strings.ContainsRune(name, '\\') || strings.ContainsRune(name, 0) {
		return ErrBadName
	}
	return ws.Rename(userID, srcShareID, srcPath, JoinRelTrim(dstDir, name))
}

// SelfNestGuard 同共享移动的防自嵌字符串级检查(不查文件系统):
// dstDir 等于 srcPath(源目录本身)或位于其子树内 → ErrTransferSelfNest。
// 仅对目录源有意义; 文件源 srcPath 无子树概念, dstDir 恰好等于 srcPath
// 时目标是"源文件自己", 同样拒绝(原地 rename 无意义且会 409)。
// 调用方: handler 同共享 move 分支(Rename 本身不查自嵌)。
func SelfNestGuard(srcPath, dstDir string) error {
	sp := strings.Trim(strings.TrimSpace(srcPath), "/")
	dd := strings.Trim(strings.TrimSpace(dstDir), "/")
	if sp == "" {
		return nil
	}
	if dd == sp || strings.HasPrefix(dd, sp+"/") {
		return ErrTransferSelfNest
	}
	return nil
}

// JoinRelTrim 拼接目标父目录与文件名(归一化 "/"); 导出给 handler 复用。
func JoinRelTrim(dstDir, name string) string {
	d := strings.Trim(strings.TrimSpace(dstDir), "/")
	if d == "" {
		return name
	}
	return d + "/" + name
}

// ---- 异步任务: 校验 + 预扫描 + 落表 + 后台执行 ----

// Start 处理复制与跨共享移动: 校验 + 预扫描 + 落任务表(running) + 起后台。
// 同共享移动应由调用方先分流到 SyncMove。
func (s *TransferService) Start(userID, mode, srcShareID, srcPath, dstShareID, dstDir string) (*TransferTask, error) {
	if mode != "copy" && mode != "move" {
		return nil, ErrBadName
	}
	if s.db == nil {
		return nil, errors.New("transfer tasks unavailable (no db)")
	}
	// 1. 源校验(读权限; 移动再加写/删权限)
	srcShare, err := s.checkSrcRead(userID, srcShareID, srcPath)
	if err != nil {
		return nil, err
	}
	if mode == "move" {
		if _, err := s.checkSrcWrite(userID, srcShareID, srcPath); err != nil {
			return nil, err
		}
	}
	srcFull, err := fsafe.ResolvePath(srcShare.MountPoint, srcPath)
	if err != nil {
		return nil, err
	}
	sfi, err := os.Lstat(srcFull)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrSourceMissing
		}
		return nil, err
	}
	if sfi.Mode()&os.ModeSymlink != 0 {
		// 符号链接源: 拒绝(不跟随不重建, 防链接指向根外内容被搬走)
		return nil, ErrForbidden
	}
	name := pathBase(srcPath)

	// 2. 目标校验
	dstShare, err := s.checkDstWrite(userID, dstShareID, dstDir)
	if err != nil {
		return nil, err
	}
	dstFull, err := s.resolveDst(dstShare.MountPoint, dstDir, name)
	if err != nil {
		return nil, err
	}
	// 目标同名已存在 → 409(不静默覆盖)
	if _, err := os.Lstat(dstFull); err == nil {
		return nil, ErrExist
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	// 防自嵌: 同共享时, 目标不得是源目录本身或其子目录
	if srcShareID == dstShareID && sfi.IsDir() {
		if isSelfOrChild(srcFull, dstFull) {
			return nil, ErrTransferSelfNest
		}
	}
	// uploadGuard: 源/目标路径有活跃上传 → 409(与写操作同语义)
	if s.uploadGuard != nil {
		if s.uploadGuard(srcShareID, srcPath) {
			return nil, ErrUploadInProgress
		}
		if s.uploadGuard(dstShareID, JoinRelTrim(dstDir, name)) {
			return nil, ErrUploadInProgress
		}
	}

	// 3. 预扫描(目录: 算总量+护栏; 文件: 单大小)
	var total, entries int64
	if sfi.IsDir() {
		total, entries, err = scanTree(srcFull)
		if err != nil {
			return nil, err
		}
	} else {
		total = sfi.Size()
		entries = 1
	}
	if entries > MaxTransferFiles {
		return nil, fmt.Errorf("%w: %d files > limit %d", ErrTransferTooBig, entries, MaxTransferFiles)
	}
	if total > MaxTransferTotalSize {
		return nil, fmt.Errorf("%w: %d bytes > limit", ErrTransferTooBig, total)
	}

	// 4. 落任务表(running)
	id := uuid.NewString()
	now := util.FmtTime(time.Now())
	_, err = s.db.Exec(`INSERT INTO transfer_tasks
		(id,user_id,mode,src_share_id,src_path,dst_share_id,dst_path,name,is_dir,
		 state,bytes_done,bytes_total,entries_done,entries_total,error,created_at,updated_at,finished_at)
		VALUES(?,?,?,?,?,?,?,?,?, 'running', 0,?,0,?,'',?,?,'')`,
		id, userID, mode, srcShareID, srcPath, dstShareID, dstDir, name, util.B2I(sfi.IsDir()),
		total, entries, now, now)
	if err != nil {
		return nil, fmt.Errorf("create transfer task: %w", err)
	}

	// 5. 起后台执行(并发上限防拖死 CIFS)
	st := &transferState{
		taskID: id, userID: userID, mode: mode,
		srcShareID: srcShareID, srcPath: srcPath,
		dstShareID: dstShareID, dstDir: dstDir, name: name, isDir: sfi.IsDir(),
		srcMount: srcShare.MountPoint, dstMount: dstShare.MountPoint,
		bytesTotal: total, entriesTotal: entries,
	}
	if !s.acquireSlot() {
		s.finishTask(st, "failed", errors.New("too many concurrent transfers"))
		return nil, errors.New("too many concurrent transfers, try again later")
	}
	go s.run(st)

	return s.GetTask(userID, id)
}

// pathBase 取相对路径最后一级文件名。
func pathBase(p string) string {
	p = strings.TrimRight(p, "/")
	if i := strings.LastIndex(p, "/"); i >= 0 {
		return p[i+1:]
	}
	return p
}

// isSelfOrChild 判断 child 是否等于 parent 或位于其子树内。
func isSelfOrChild(parent, child string) bool {
	rel, err := filepath.Rel(filepath.Clean(parent), filepath.Clean(child))
	if err != nil {
		return true // 解析失败按自嵌拒(fail-closed)
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)))
}

// scanTree 预扫描目录树: 返回总字节数与文件数; 护栏超限返回对应错误。
// 符号链接一律拒绝(fail-closed: 不跟随不重建)。
func scanTree(root string) (int64, int64, error) {
	var total, files int64
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, rerr := filepath.Rel(root, p)
		if rerr != nil {
			return rerr
		}
		if d.IsDir() {
			if rel != "." && strings.Count(rel, string(os.PathSeparator)) >= MaxTransferDepth {
				return ErrTransferTooDeep
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: symlink %q in tree", ErrForbidden, p)
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		total += fi.Size()
		files++
		if files > MaxTransferFiles || total > MaxTransferTotalSize {
			return ErrTransferTooBig
		}
		return nil
	})
	if err != nil {
		return 0, 0, err
	}
	return total, files, nil
}

// acquireSlot 并发槽(上限 maxConcurrentTransfers)。
func (s *TransferService) acquireSlot() bool {
	s.activeG.Lock()
	defer s.activeG.Unlock()
	if s.active >= maxConcurrentTransfers {
		return false
	}
	s.active++
	return true
}

func (s *TransferService) releaseSlot() {
	s.activeG.Lock()
	defer s.activeG.Unlock()
	if s.active > 0 {
		s.active--
	}
}

// transferState 异步任务运行期状态。
type transferState struct {
	taskID       string
	userID       string
	mode         string // copy | move
	srcShareID   string
	srcPath      string
	dstShareID   string
	dstDir       string
	name         string
	isDir        bool
	srcMount     string
	dstMount     string
	bytesDone    int64
	entriesDone  int64
	bytesTotal   int64
	entriesTotal int64
	srcDeleted   bool // 跨共享移动: 源已删(终态语义用)
}

// run 后台执行入口: 成功 → completed; 失败 → 清理临时产物 + failed。
// 跨共享移动: 目标完整落盘后才删源; 删除失败 → failed + 源保留。
func (s *TransferService) run(st *transferState) {
	defer s.releaseSlot()
	defer func() {
		if r := recover(); r != nil {
			s.logger.Error("transfer panic", "task", st.taskID, "panic", fmt.Sprint(r))
			s.cleanupTmp(st)
			s.finishTask(st, "failed", fmt.Errorf("internal panic: %v", r))
		}
	}()
	err := s.transfer(st)
	if err != nil {
		s.cleanupTmp(st)
		s.finishTask(st, "failed", err)
		return
	}
	if st.mode == "move" && st.srcShareID != st.dstShareID {
		if err := s.removeSource(st); err != nil {
			s.finishTask(st, "failed", fmt.Errorf("target complete but source deletion failed (source kept): %w", err))
			return
		}
		st.srcDeleted = true
	}
	s.finishTask(st, "completed", nil)
}

// transfer 主搬运逻辑(文件/目录 × 复制/跨共享移动)。
func (s *TransferService) transfer(st *transferState) error {
	srcFull, err := fsafe.ResolvePath(st.srcMount, st.srcPath)
	if err != nil {
		return err
	}
	sfi, err := os.Lstat(srcFull)
	if err != nil {
		return ErrSourceMissing
	}
	if sfi.IsDir() {
		return s.transferDir(st, srcFull)
	}
	return s.transferFile(st, srcFull, sfi)
}

// transferFile 单文件流式复制: 源 → 目标临时名(校验大小) → 原子 rename。
func (s *TransferService) transferFile(st *transferState, srcFull string, sfi os.FileInfo) error {
	dstFull, err := s.resolveDst(st.dstMount, st.dstDir, st.name)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(dstFull); err == nil {
		return ErrExist // 任务运行期间目标被占用 → 失败(不覆盖)
	}
	tmpFull := filepath.Join(filepath.Dir(dstFull), tmpNameFor(st.taskID, st.name))
	if err := s.copyFileStreaming(srcFull, tmpFull, st); err != nil {
		_ = os.Remove(tmpFull)
		return err
	}
	// 大小校验(fail closed: 不一致即失败清理)
	tfi, err := os.Lstat(tmpFull)
	if err != nil {
		return fmt.Errorf("stat temp: %w", err)
	}
	if tfi.Size() != sfi.Size() {
		_ = os.Remove(tmpFull)
		return fmt.Errorf("size mismatch: src=%d tmp=%d", sfi.Size(), tfi.Size())
	}
	if err := os.Rename(tmpFull, dstFull); err != nil {
		_ = os.Remove(tmpFull)
		if isPermissionErr(err) {
			return fmt.Errorf("%w: rename to target: %v", ErrPermission, err)
		}
		return fmt.Errorf("rename to target: %w", err)
	}
	s.updateProgress(st, sfi.Size(), 1)
	return nil
}

// transferDir 目录递归: 目标先建隐藏临时根目录, 逐子项流式复制+逐个
// 大小校验; 整树落盘成功后原子 rename 到最终名; 失败清理整棵临时树。
func (s *TransferService) transferDir(st *transferState, srcFull string) error {
	dstFull, err := s.resolveDst(st.dstMount, st.dstDir, st.name)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(dstFull); err == nil {
		return ErrExist
	}
	tmpFull := filepath.Join(filepath.Dir(dstFull), tmpNameFor(st.taskID, st.name))
	if err := os.Mkdir(tmpFull, 0o755); err != nil {
		if isPermissionErr(err) {
			return fmt.Errorf("%w: mkdir target temp: %v", ErrPermission, err)
		}
		return fmt.Errorf("mkdir target temp: %w", err)
	}
	err = filepath.WalkDir(srcFull, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		rel, rerr := filepath.Rel(srcFull, p)
		if rerr != nil {
			return rerr
		}
		target := tmpFull
		if rel != "." {
			target = filepath.Join(tmpFull, rel)
		}
		if d.IsDir() {
			if rel == "." {
				return nil // 临时根已建
			}
			if err := os.Mkdir(target, 0o755); err != nil {
				return err
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: symlink %q in tree", ErrForbidden, p)
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		if err := s.copyFileStreaming(p, target, st); err != nil {
			return err
		}
		tfi, err := os.Lstat(target)
		if err != nil {
			return fmt.Errorf("stat copied %q: %w", rel, err)
		}
		if tfi.Size() != fi.Size() {
			return fmt.Errorf("size mismatch at %q: src=%d dst=%d", rel, fi.Size(), tfi.Size())
		}
		s.updateProgress(st, fi.Size(), 1)
		return nil
	})
	if err != nil {
		_ = os.RemoveAll(tmpFull)
		return err
	}
	// 整树落盘成功 → 原子 rename 到最终名(同目录内)
	if err := os.Rename(tmpFull, dstFull); err != nil {
		_ = os.RemoveAll(tmpFull)
		if isPermissionErr(err) {
			return fmt.Errorf("%w: rename tree to target: %v", ErrPermission, err)
		}
		return fmt.Errorf("rename tree to target: %w", err)
	}
	return nil
}

// copyFileStreaming 流式复制(1MB 缓冲, 严禁整文件读内存), 带进度累计。
func (s *TransferService) copyFileStreaming(src, dst string, st *transferState) error {
	in, err := os.Open(src)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrSourceMissing
		}
		return fmt.Errorf("open source: %w", err)
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		if isPermissionErr(err) {
			return fmt.Errorf("%w: create target: %v", ErrPermission, err)
		}
		return fmt.Errorf("create target: %w", err)
	}
	defer out.Close()
	buf := make([]byte, transferIOBuf)
	n, err := io.CopyBuffer(out, in, buf)
	if err != nil {
		return fmt.Errorf("copy %q: %w", filepath.Base(src), err)
	}
	st.bytesDone += n
	s.persistProgress(st)
	return nil
}

// tmpNameFor 目标侧隐藏临时名: ..swp-tmp-<taskID前8位>-<原名>。
func tmpNameFor(taskID, name string) string {
	prefix8 := taskID
	if len(prefix8) > 8 {
		prefix8 = prefix8[:8]
	}
	return transferTmpPrefix + prefix8 + "-" + name
}

// cleanupTmp 失败清理: 移除目标侧临时产物(目录树/文件)。
func (s *TransferService) cleanupTmp(st *transferState) {
	dstShare, err := s.shareRepo.GetByID(st.dstShareID)
	if err != nil {
		return
	}
	tmpFull := filepath.Join(dstShare.MountPoint, strings.Trim(st.dstDir, "/"), tmpNameFor(st.taskID, st.name))
	if _, err := os.Lstat(tmpFull); err != nil {
		return
	}
	_ = os.RemoveAll(tmpFull)
}

// removeSource 跨共享移动删源(目标已完整落盘后调用)。
// 删除失败返回错误 → 任务 failed, 源保留(绝不丢数据)。
func (s *TransferService) removeSource(st *transferState) error {
	srcFull, err := fsafe.ResolvePath(st.srcMount, st.srcPath)
	if err != nil {
		return err
	}
	if err := os.RemoveAll(srcFull); err != nil {
		if isPermissionErr(err) {
			return fmt.Errorf("%w: remove source: %v", ErrPermission, err)
		}
		return fmt.Errorf("remove source: %w", err)
	}
	return nil
}

// ---- 进度与状态机 ----

func (s *TransferService) updateProgress(st *transferState, bytes, entries int64) {
	m := s.taskLock(st.taskID)
	m.Lock()
	defer m.Unlock()
	st.bytesDone += bytes
	st.entriesDone += entries
}

// persistProgress 节流落库(每文件完成即落; 流中不逐块落)。
func (s *TransferService) persistProgress(st *transferState) {
	if s.db == nil {
		return
	}
	m := s.taskLock(st.taskID)
	m.Lock()
	defer m.Unlock()
	_, _ = s.db.Exec(`UPDATE transfer_tasks SET bytes_done=?, entries_done=?, updated_at=? WHERE id=? AND state='running'`,
		st.bytesDone, st.entriesDone, util.FmtTime(time.Now()), st.taskID)
}

// finishTask 终态写入(条件更新: running → 终态, 单向不可逆)+审计。
func (s *TransferService) finishTask(st *transferState, state string, opErr error) {
	now := util.FmtTime(time.Now())
	errText := ""
	if opErr != nil {
		errText = opErr.Error()
		if len(errText) > 500 {
			errText = errText[:500]
		}
	}
	if s.db != nil {
		_, _ = s.db.Exec(`UPDATE transfer_tasks SET state=?, error=?, bytes_done=?, entries_done=?, updated_at=?, finished_at=?
			WHERE id=? AND state='running'`,
			state, errText, st.bytesDone, st.entriesDone, now, now, st.taskID)
	}
	if s.auditor != nil {
		action := "transfer_" + st.mode
		resource := st.srcShareID + ":" + st.srcPath
		detail := fmt.Sprintf("mode=%s src=%s:%s dst=%s:%s state=%s bytes=%d entries=%d",
			st.mode, st.srcShareID, st.srcPath, st.dstShareID, JoinRelTrim(st.dstDir, st.name), state, st.bytesDone, st.entriesDone)
		if opErr != nil {
			detail += " err=" + errText
		}
		if st.mode == "move" && st.srcShareID != st.dstShareID && st.srcDeleted {
			detail += " src_removed=1"
		}
		s.auditor.LogTransferEvent(st.userID, action, resource, detail, opErr == nil)
	}
	if s.logger != nil {
		s.logger.Info("transfer finished", "task", st.taskID, "mode", st.mode, "state", state,
			"src", st.srcShareID+":"+st.srcPath, "dst", st.dstShareID+":"+JoinRelTrim(st.dstDir, st.name), "err", errText)
	}
}

// GetTask 查询任务(归属校验: 只能查自己的; 统一 404 防探测)。
func (s *TransferService) GetTask(userID, id string) (*TransferTask, error) {
	if s.db == nil {
		return nil, ErrTransferTaskNotFound
	}
	var owner string
	err := s.db.QueryRow(`SELECT user_id FROM transfer_tasks WHERE id=?`, id).Scan(&owner)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrTransferTaskNotFound
		}
		return nil, err
	}
	if owner != userID {
		return nil, ErrTransferTaskNotFound
	}
	return s.scanTask(id)
}

// scanTask 按 id 读任务行。
func (s *TransferService) scanTask(id string) (*TransferTask, error) {
	var t TransferTask
	var isDir int
	err := s.db.QueryRow(`SELECT id,mode,src_share_id,src_path,dst_share_id,dst_path,name,is_dir,
		state,bytes_done,bytes_total,entries_done,entries_total,error,created_at,updated_at,finished_at
		FROM transfer_tasks WHERE id=?`, id).
		Scan(&t.ID, &t.Mode, &t.SrcShareID, &t.SrcPath, &t.DstShareID, &t.DstPath, &t.Name, &isDir,
			&t.State, &t.BytesDone, &t.BytesTotal, &t.EntriesDone, &t.EntriesTotal, &t.Error,
			&t.CreatedAt, &t.UpdatedAt, &t.FinishedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrTransferTaskNotFound
		}
		return nil, err
	}
	t.IsDir = isDir == 1
	return &t, nil
}

// ListMyTasks 当前用户的任务列表(最近 50 条, 含终态)。
func (s *TransferService) ListMyTasks(userID string) ([]TransferTask, error) {
	if s.db == nil {
		return []TransferTask{}, nil
	}
	rows, err := s.db.Query(`SELECT id,mode,src_share_id,src_path,dst_share_id,dst_path,name,is_dir,
		state,bytes_done,bytes_total,entries_done,entries_total,error,created_at,updated_at,finished_at
		FROM transfer_tasks WHERE user_id=? ORDER BY created_at DESC LIMIT 50`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TransferTask{}
	for rows.Next() {
		var t TransferTask
		var isDir int
		if err := rows.Scan(&t.ID, &t.Mode, &t.SrcShareID, &t.SrcPath, &t.DstShareID, &t.DstPath, &t.Name, &isDir,
			&t.State, &t.BytesDone, &t.BytesTotal, &t.EntriesDone, &t.EntriesTotal, &t.Error,
			&t.CreatedAt, &t.UpdatedAt, &t.FinishedAt); err != nil {
			return nil, err
		}
		t.IsDir = isDir == 1
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt > out[j].CreatedAt })
	return out, nil
}

// WaitDone 等待任务终态(测试/优雅退出用; 超时返回 false)。
func (s *TransferService) WaitDone(taskID string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		t, err := s.scanTask(taskID)
		if err == nil && t.State != "running" {
			return true
		}
		time.Sleep(200 * time.Millisecond)
	}
	return false
}