// Package uploadservice 分片上传服务(阶段 3)。
//
// 架构决策见 docs/DESISIONS.md H 节(Q1~Q4), 此处只记实现要点:
//   - 分片落本地盘 uploadsDir/<uploadId>/<index>(容器磁盘, 共享外);
//   - complete: 分片顺序拼到 CIFS 目标同目录的隐藏临时名 ..swp-tmp-<uid8>,
//     同 fs rename 到最终名(原子), 用户永远看不到半成品;
//   - 幂等: init 靠部分唯一索引(active uploading 唯一); chunk 靠主键覆盖写;
//     complete 靠状态机单向迁移;
//   - TTL: 判活依据是 uploads.updated_at(最后一片到达时间), 不是目录 mtime。
package service

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/lang/samba-web-platform/backend/internal/fsafe"
	"github.com/lang/samba-web-platform/backend/internal/model"
	"github.com/lang/samba-web-platform/backend/internal/operator"
)

// 上传相关错误(handler 映射状态码)。
var (
	ErrUploadNotFound    = errors.New("upload not found")           // → 404
	ErrUploadConflict    = errors.New("upload conflict")             // → 409
	ErrChunkMismatch     = errors.New("chunk checksum mismatch")     // → 409
	ErrChunksMissing     = errors.New("chunks missing")              // → 409
	ErrUploadTooLarge    = errors.New("upload exceeds size limit")   // → 400
	ErrInsufficientSpace = errors.New("insufficient free space")     // → 400(容量校验)
	ErrUploadInProgress  = errors.New("upload in progress on path")  // → 409
	ErrUploadNotComplete = errors.New("upload not in uploading state") // → 409
	// ErrUploadOwnership 2026-12-11 review P0: uploadID 不属于当前用户。
	// 统一映射 403(与越权访问共享同语义; 不泄露 upload 是否存在之外的信息)。
	ErrUploadOwnership = errors.New("upload does not belong to current user") // → 403
)

// 常量(与 DESISIONS H/Q3 一致; 2026-12-09 问题四调整)。
const (
	// 32MB/片: 大疆 14-28GB 视频 → 438~875 片(8MB 时要 1750~3500 片, 元数据/请求数爆炸)。
	// 前端 upload.ts CHUNK_SIZE 必须同步; Nginx client_max_body_size 同步 40m。
	ChunkSize     = 32 * 1024 * 1024 // 32MB
	// 1TB: 老大拍板去掉实际限制按 1TB 封顶(原 50GB 只够大疆单文件)。
	// ⚠️ 分片暂存在容器本地盘 /app/data/uploads(宿主机 / 分区), 单个 1TB 上传会打爆
	// 宿主机磁盘 — 真正的护栏是 Init 的共享剩余空间校验 + 前端 free_bytes 拦截,
	// 改这个值前先看宿主机 df。
	MaxUploadSize = 1024 * 1024 * 1024 * 1024 // 1TB
	// 36MB: 32MB 片 + http 头余量(Nginx client_max_body_size 同步 40m)。
	MaxChunkBody = 36 * 1024 * 1024 // 36MB
	TTLDuration  = 24 * time.Hour   // 未完成上传保留期
	tmpPrefix    = "..swp-tmp-"     // CIFS 上隐藏临时名前缀(浏览 API 过滤)
)

// UploadInfo 上传会话元数据(API 返回)。
type UploadInfo struct {
	UploadID    string `json:"upload_id"`
	ShareID     string `json:"share_id"`
	UserID      string `json:"-"` // 归属用户(2026-12-11 review P0): 不出 API, 仅 service 层归属校验用
	TargetPath  string `json:"target_path"`
	TotalSize   int64  `json:"total_size"`
	ChunkSize   int64  `json:"chunk_size"`
	ChunkCount  int    `json:"chunk_count"`
	Received    []int  `json:"received"` // 已收片 index
	Missing     []int  `json:"missing"`  // 缺失片 index
	State       string `json:"state"`
	// Overwrite 显式覆盖上传(2026-12-21 老大拍板): 1 且目标已存在时合并阶段
	// 以 rename 原子替换旧文件(审计标注); 0(默认)行为不变(目标存在→拒绝)。
	Overwrite   bool   `json:"overwrite"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
	CompletedAt string `json:"completed_at,omitempty"`
}

// UploadService 分片上传服务。
type UploadService struct {
	db         *sql.DB
	shareRepo  ShareGetter
	accessRepo AccessChecker
	uploadsDir string // 本地分片暂存目录(容器盘)
	now        func() time.Time
	// mounter 容量探测(带超时+TTL缓存+singleflight)。2026-12-09 review 修复:
	// Init 的容量校验此前裸调 statfs, CIFS 僵死时 init 卡死。走 Mounter.Usage。
	mounter *operator.Mounter
	// mergeDone 后台合并 goroutine 收尾信号(测试/优雅退出用)。
	// 并发 Complete 的防护不在这里 — 由 DB 条件更新占坑完成
	// (UPDATE ... SET state='merging' WHERE state='uploading', 见 Complete)。
	mergeDone chan struct{}
	// auditor 合并终态审计(2026-12-13): doMerge 成功/失败各写一条 audit 事件。
	// 背景: slog 随容器重启蒸发, 56GB 文件悬案查不到合并终态 — audit.db 才是
	// 可考古的证据链。nil 时跳过(单测环境); main.go 注入 *audit.Logger。
	auditor MergeAuditor
}

// MergeAuditor 合并终态审计接口(service 层最小面, *audit.Logger 满足)。
// 实现必须非阻塞(audit.Logger.Log 是缓冲通道+后台worker, 满则丢不反压)。
type MergeAuditor interface {
	LogMergeEvent(userID, action, resource, detail string, ok bool)
}

// SetMergeAuditor 注入合并审计(main.go 装配; 不调用则不写审计, 单测友好)。
func (s *UploadService) SetMergeAuditor(a MergeAuditor) { s.auditor = a }

// mergeAudit 写合并终态审计(nil 安全 + recover 兜底: 审计绝不能拖垮合并)。
func (s *UploadService) mergeAudit(userID, action, resource, detail string, ok bool) {
	if s.auditor == nil {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			slog.Error("merge audit panic swallowed", "action", action, "panic", r)
		}
	}()
	s.auditor.LogMergeEvent(userID, action, resource, detail, ok)
}

// NewUploadService 创建上传服务。uploadsDir 必须已存在或可创建。
// mounter 传 nil 时容量校验跳过(测试环境)。
func NewUploadService(db *sql.DB, shareRepo ShareGetter, accessRepo AccessChecker, uploadsDir string, mounter *operator.Mounter) *UploadService {
	_ = os.MkdirAll(uploadsDir, 0o750)
	return &UploadService{
		db:         db,
		shareRepo:  shareRepo,
		accessRepo: accessRepo,
		uploadsDir: uploadsDir,
		now:        time.Now,
		mounter:    mounter,
		mergeDone:  make(chan struct{}, 64),
	}
}

// Init 创建上传会话(幂等)。
// 同 (share, user, target) 已有活跃上传:
//   - 参数完全一致(totalSize/chunkCount/overwrite 相同) → 返回已有 uploadId(resumed=true);
//   - 参数不同 → ErrUploadConflict(必须显式 abort)。
// overwrite(2026-12-21 显式覆盖, 老大拍板): 1 时合并阶段允许替换同名已存在文件;
// 权限检查与普通上传完全一致(checkWriteAccess 先行, fail-closed), 覆盖不绕过任何校验。
func (s *UploadService) Init(userID, shareID, targetPath string, totalSize int64, chunkCount int, overwrite bool) (*UploadInfo, bool, error) {
	if totalSize <= 0 {
		return nil, false, fmt.Errorf("%w: total_size must be positive", ErrUploadTooLarge)
	}
	if totalSize > MaxUploadSize {
		return nil, false, fmt.Errorf("%w: %d > %d", ErrUploadTooLarge, totalSize, MaxUploadSize)
	}
	if chunkCount <= 0 || int64(chunkCount)*ChunkSize < totalSize {
		return nil, false, fmt.Errorf("invalid chunk_count: %d chunks x %d bytes < %d bytes", chunkCount, ChunkSize, totalSize)
	}

	// 权限 + 共享(目录级 ACL: targetPath 必须落在授权子树内, fail-closed)
	if _, err := s.checkWriteAccess(userID, shareID, targetPath); err != nil {
		return nil, false, err
	}
	share, err := s.shareRepo.GetByID(shareID)
	if err != nil {
		return nil, false, err
	}
	// 容量校验(防爆盘): 剩余空间不足直接拒, 不留半成品。
	// 2026-12-09 review 修复: 走 Mounter.Usage(带 3s 超时+TTL 缓存+singleflight),
	// 绝不裸调 statfs — CIFS 僵死时裸 statfs 会 hang 死 init 请求。
	// statfs 失败(挂载离线等)不拦 — 后续写操作自会报错, 这里只拦"确定不够"。
	if s.mounter != nil {
		if u := s.mounter.Usage(context.Background(), *share); u != nil && totalSize > u.FreeBytes {
			return nil, false, fmt.Errorf("%w: need %d bytes, free %d bytes on %s",
				ErrInsufficientSpace, totalSize, u.FreeBytes, share.MountPoint)
		}
	}
	// 目标路径安全(2b 的父目录链校验; 目标文件本身可以不存在)
	if _, _, err := fsafe.ResolveWritePath(share.MountPoint, targetPath); err != nil {
		return nil, false, err
	}
	// 目标路径已有活跃上传? (init 幂等入口)
	existing, err := s.getActiveUpload(shareID, userID, targetPath)
	if err != nil {
		return nil, false, err
	}
	if existing != nil {
		if existing.TotalSize == totalSize && existing.ChunkCount == chunkCount && existing.Overwrite == overwrite {
			return existing, true, nil // 幂等: 同参数重复 init → 同一 uploadId
		}
		return nil, false, fmt.Errorf("%w: active upload %s exists with different params (abort it first)", ErrUploadConflict, existing.UploadID)
	}

	// 该目标路径是否有其他用户的活跃上传(防并发写同一路径)
	if u := s.anyActiveUploadOnPath(shareID, targetPath); u != nil {
		return nil, false, fmt.Errorf("%w: %s", ErrUploadInProgress, u.UploadID)
	}

	id := uuid.New().String()
	dir := filepath.Join(s.uploadsDir, id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, false, fmt.Errorf("create upload dir: %w", err)
	}
	nowStr := s.now().UTC().Format(time.RFC3339Nano)
	ow := 0
	if overwrite {
		ow = 1
	}
	_, err = s.db.Exec(`INSERT INTO uploads(id,share_id,user_id,target_path,total_size,chunk_size,chunk_count,state,overwrite,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,'uploading',?,?,?)`,
		id, shareID, userID, targetPath, totalSize, ChunkSize, chunkCount, ow, nowStr, nowStr)
	if err != nil {
		// 部分唯一索引兜底: 并发 init 同参数 → 回查返回已有的
		if strings.Contains(err.Error(), "UNIQUE") {
			_ = os.RemoveAll(dir)
			existing, err2 := s.getActiveUpload(shareID, userID, targetPath)
			if err2 == nil && existing != nil && existing.TotalSize == totalSize && existing.ChunkCount == chunkCount && existing.Overwrite == overwrite {
				return existing, true, nil
			}
			return nil, false, fmt.Errorf("%w: concurrent init", ErrUploadConflict)
		}
		return nil, false, fmt.Errorf("insert upload: %w", err)
	}
	info, err := s.loadUpload(id)
	return info, false, err
}

// PutChunk 收一个分片(幂等: 重复传同片覆盖写, 返回当前状态)。
// body 流式写盘 + 同步算 SHA-256, 与声明值不符则删片返回 ErrChunkMismatch。
// merging 中的上传拒收新片(后台合并正在读分片, 此时覆盖写会拼出坏文件)。
// 2026-12-11 review P0: userID 归属校验 — uploadID 是能力凭证的旧设计作废,
// 非属主一律 ErrUploadOwnership(403), 不再依赖"UUID 猜不到"当防线。
// 注意: 归属校验先于状态检查 — 别人的上传连"它处于什么状态"都不该泄露。
func (s *UploadService) PutChunk(userID, uploadID string, index int, body io.Reader, declaredSHA string) (*UploadInfo, error) {
	u, err := s.loadUpload(uploadID)
	if err != nil {
		return nil, err
	}
	if err := s.checkOwnership(u, userID); err != nil {
		return nil, err
	}
	if u.State != "uploading" {
		return nil, fmt.Errorf("%w: state=%s", ErrUploadNotComplete, u.State)
	}
	if index < 0 || index >= u.ChunkCount {
		return nil, fmt.Errorf("chunk index out of range: %d (count=%d)", index, u.ChunkCount)
	}

	// 流式写临时文件 + hash
	tmp := filepath.Join(s.uploadsDir, uploadID, fmt.Sprintf(".part-%d", index))
	f, err := os.Create(tmp)
	if err != nil {
		return nil, fmt.Errorf("create chunk tmp: %w", err)
	}
	h := sha256.New()
	w := io.MultiWriter(f, h)
	n, copyErr := io.Copy(w, body)
	f.Close()
	if copyErr != nil {
		_ = os.Remove(tmp)
		return nil, fmt.Errorf("write chunk: %w", copyErr)
	}
	got := hex.EncodeToString(h.Sum(nil))
	if declaredSHA != "" && got != strings.ToLower(declaredSHA) {
		_ = os.Remove(tmp) // 校验失败该片不落盘
		return nil, fmt.Errorf("%w: index=%d declared=%s got=%s", ErrChunkMismatch, index, declaredSHA, got)
	}
	// 大小校验: 非最后一片必须正好 ChunkSize
	isLast := index == u.ChunkCount-1
	expect := int64(ChunkSize)
	if isLast {
		expect = u.TotalSize - int64(index)*ChunkSize
	}
	if n != expect {
		_ = os.Remove(tmp)
		return nil, fmt.Errorf("chunk size mismatch: index=%d got=%d want=%d", index, n, expect)
	}

	// 原子落位: .part-N → N(同目录 rename, 本地 fs 原子)
	final := filepath.Join(s.uploadsDir, uploadID, fmt.Sprintf("%d", index))
	if err := os.Rename(tmp, final); err != nil {
		_ = os.Remove(tmp)
		return nil, fmt.Errorf("finalize chunk: %w", err)
	}

	nowStr := s.now().UTC().Format(time.RFC3339Nano)
	// 分片元数据 upsert(幂等: 重复传同片覆盖)
	_, err = s.db.Exec(`INSERT INTO upload_chunks(upload_id,chunk_index,size,sha256,received_at)
		VALUES(?,?,?,?,?) ON CONFLICT(upload_id,chunk_index) DO UPDATE SET
		size=excluded.size, sha256=excluded.sha256, received_at=excluded.received_at`,
		uploadID, index, n, got, nowStr)
	if err != nil {
		return nil, fmt.Errorf("record chunk: %w", err)
	}
	// 更新 uploads.updated_at(TTL 判活依据 = 最后一片到达时间)
	if _, err := s.db.Exec(`UPDATE uploads SET updated_at=? WHERE id=?`, nowStr, uploadID); err != nil {
		return nil, fmt.Errorf("touch upload: %w", err)
	}
	return s.loadUpload(uploadID)
}

// Status 返回上传会话状态(含缺失片列表)。2026-12-11 review P0: 归属校验。
func (s *UploadService) Status(userID, uploadID string) (*UploadInfo, error) {
	u, err := s.loadUpload(uploadID)
	if err != nil {
		return nil, err
	}
	if err := s.checkOwnership(u, userID); err != nil {
		return nil, err
	}
	return u, nil
}

// checkOwnership 校验上传会话归属(2026-12-11 review P0)。
// 非属主一律拒绝; 不区分"不存在"与"别人的"(loadUpload 已先行 404)。
func (s *UploadService) checkOwnership(u *UploadInfo, userID string) error {
	if u.UserID != userID {
		return fmt.Errorf("%w: upload=%s", ErrUploadOwnership, u.UploadID)
	}
	return nil
}

// Complete 触发合并(2026-12-09 review 修复: 异步化)。
// 旧版同步合并: 50GB 文件 = 读 50GB 本地盘 + 写 50GB CIFS + fsync,
// HTTP 请求挂几分钟必超时。新版:
//  1. 校验(归属/片齐/状态/目标不存在) → 状态 uploading→merging(条件更新占坑,
//     防并发 Complete 各自拼一遍文件);
//  2. 立即返回(当前状态 merging), handler 映射 202 Accepted;
//  3. 后台 goroutine 执行实际合并, 成功→completed, 失败→merge_failed;
//  4. 前端轮询 status 接口看终态。
// 幂等: 已 completed → 直接返回; merging 中 → 返回 merging(不重复合并)。
// 2026-12-11 review P0: ① userID 归属校验(先于一切状态分支, 别人的上传连
// completed/merging 状态都不泄露); ② 占坑前复查 checkWriteAccess — init 后
// 权限被撤销的上传拒绝进入合并; doMerge 内落盘前还有一道复查(防占坑后窗口),
// 那道失败才落 merge_failed。
func (s *UploadService) Complete(userID, uploadID string) (*UploadInfo, error) {
	u, err := s.loadUpload(uploadID)
	if err != nil {
		return nil, err
	}
	// 2026-12-11 review P0: userID 归属校验(先于一切状态分支 — 别人的上传
	// 连 completed/merging 状态与"缺几片"都不该泄露)。
	if err := s.checkOwnership(u, userID); err != nil {
		return nil, err
	}
	// 幂等: 已 completed → 直接返回成功(不重复合并)
	if u.State == "completed" {
		return u, nil
	}
	// merging 中 → 已有后台合并在跑, 直接返回当前状态(防并发 Complete)
	if u.State == "merging" {
		return u, nil
	}
	if u.State != "uploading" {
		return nil, fmt.Errorf("%w: state=%s", ErrUploadNotComplete, u.State)
	}
	if len(u.Missing) > 0 {
		return nil, fmt.Errorf("%w: %d chunks missing (first: %d)", ErrChunksMissing, len(u.Missing), u.Missing[0])
	}
	// 2026-12-11 review P0: 合并落盘前复查写权限(init 后可能被管理员撤销)。
	// fail-closed: 查询出错同样拒绝(complete 是低频管理型操作, 多查一次可接受)。
	// 目录级 ACL(2026-12-11): 复查带上目标路径 — init 后授权被收窄到别的
	// 子树时, 这里同样拦下(不落 merging)。
	if _, err := s.checkWriteAccess(userID, u.ShareID, u.TargetPath); err != nil {
		return nil, err
	}

	// 占坑: uploading→merging 条件更新。并发 Complete 时只有一个 RowsAffected=1,
	// 其余拿到 0 → 重读状态返回 merging(幂等), 绝不重复起合并 goroutine。
	nowStr := s.now().UTC().Format(time.RFC3339Nano)
	res, err := s.db.Exec(`UPDATE uploads SET state='merging', updated_at=? WHERE id=? AND state='uploading'`,
		nowStr, uploadID)
	if err != nil {
		return nil, fmt.Errorf("mark merging: %w", err)
	}
	if aff, _ := res.RowsAffected(); aff == 0 {
		// 被并发请求抢了: 重读返回当前状态(merging 或已完成)
		return s.loadUpload(uploadID)
	}

	// 后台合并(立即返回, 不阻塞 HTTP)。mergeDone 信号供测试/优雅退出等待。
	go func() {
		defer func() { s.mergeDone <- struct{}{} }()
		s.doMerge(uploadID)
	}()

	u.State = "merging"
	u.UpdatedAt = nowStr
	return u, nil
}

// doMerge 后台合并执行体(Complete 占坑成功后调用)。
// 流程: CIFS 目标同目录建 ..swp-tmp-<uid8> → 顺序拼片 → 同 fs rename 到最终名
// → 删分片目录 → 状态 completed; 任一步失败 → 状态 merge_failed(分片保留,
// 用户可 abort 或重试)。目标已存在: 无标志拒绝; overwrite=1 且为普通文件时
// rename 原子替换旧文件(审计标注 overwrite=1+old_size, 2026-12-21)。
// 2026-12-11 review P0: 进入实际 IO 前最后一道写权限复查(纵深防御 —
// Complete 入口已查过一次, 此处防"占坑后、合并前"窗口内权限被撤)。
func (s *UploadService) doMerge(uploadID string) {
	var u *UploadInfo // fail() 审计要用(u 未加载时 nil → resource 兜底 uploadID)
	fail := func(err error) {
		slog.Error("upload merge failed", "upload", uploadID, "err", err)
		nowStr := s.now().UTC().Format(time.RFC3339Nano)
		if _, uerr := s.db.Exec(`UPDATE uploads SET state='merge_failed', updated_at=? WHERE id=? AND state='merging'`,
			nowStr, uploadID); uerr != nil {
			slog.Error("mark merge_failed", "upload", uploadID, "err", uerr)
		}
		// 2026-12-13: 失败终态进 audit(悬案教训 — slog 随容器重启蒸发)。
		// fail 可能在 loadUpload 成功前被调(u==nil) → resource 用 uploadID 兜底。
		res, uid := uploadID, ""
		if u != nil {
			res, uid = u.TargetPath, u.UserID
		}
		s.mergeAudit(uid, "upload_merge_failed", res, "err="+err.Error(), false)
	}

	var err error
	u, err = s.loadUpload(uploadID)
	if err != nil {
		fail(err)
		return
	}
	// 2026-12-11 review P0: 合并落盘前复查写权限, 被撤销 → merge_failed 拒绝合并。
	// 目录级 ACL(2026-12-11): 复查带目标路径 — 占坑后授权被收窄到别的子树
	// 同样拒绝落盘(纵深防御最后一道)。
	if ok, aerr := s.accessRepo.CanWrite(u.UserID, u.ShareID, u.TargetPath); aerr != nil || !ok {
		fail(fmt.Errorf("write access revoked before merge: ok=%v err=%v", ok, aerr))
		return
	}
	share, err := s.shareRepo.GetByID(u.ShareID)
	if err != nil {
		fail(fmt.Errorf("get share: %w", err))
		return
	}
	// 目标路径再校验一次(防 init 后挂载点变化等边角)
	parent, name, err := fsafe.ResolveWritePath(share.MountPoint, u.TargetPath)
	if err != nil {
		fail(err)
		return
	}
	finalPath := filepath.Join(parent, name)

	// 目标已存在 → 无覆盖标志拒绝(不静默覆盖, 与 2b rename 语义一致);
	// 显式覆盖(2026-12-21 老大拍板): overwrite=1 且目标是普通文件 → 记下旧
	// 文件尺寸供审计取证, 最终由同 fs rename 原子替换; 目录目标永不覆盖
	// (与无标志同样拒绝, 既有语义一字不变)。
	targetExisted := false
	oldSize := int64(0)
	if fi, lerr := os.Lstat(finalPath); lerr == nil {
		if fi.IsDir() || !u.Overwrite {
			fail(fmt.Errorf("target already exists"))
			return
		}
		targetExisted = true
		oldSize = fi.Size()
	}

	// CIFS 同目录隐藏临时文件
	tmpName := tmpPrefix + uploadID[:8]
	tmpPath := filepath.Join(parent, tmpName)
	out, err := os.Create(tmpPath)
	if err != nil {
		fail(fmt.Errorf("create merge tmp: %w", err))
		return
	}
	mergeOK := false
	defer func() {
		if !mergeOK {
			_ = os.Remove(tmpPath)
		}
	}()

	// 顺序拼片(流式, 峰值内存 32KB)
	whole := sha256.New()
	mw := io.MultiWriter(out, whole)
	for i := 0; i < u.ChunkCount; i++ {
		f, err := os.Open(filepath.Join(s.uploadsDir, uploadID, fmt.Sprintf("%d", i)))
		if err != nil {
			out.Close()
			fail(fmt.Errorf("open chunk %d: %w", i, err))
			return
		}
		_, err = io.Copy(mw, f)
		f.Close()
		if err != nil {
			out.Close()
			fail(fmt.Errorf("merge chunk %d: %w", i, err))
			return
		}
	}
	if err := out.Sync(); err != nil {
		out.Close()
		fail(fmt.Errorf("sync merged: %w", err))
		return
	}
	out.Close()

	// 同 fs rename(CIFS 内原子)
	if err := os.Rename(tmpPath, finalPath); err != nil {
		fail(fmt.Errorf("rename merged: %w", err))
		return
	}
	mergeOK = true

	// 清理分片目录 + 状态迁移
	_ = os.RemoveAll(filepath.Join(s.uploadsDir, uploadID))
	nowStr := s.now().UTC().Format(time.RFC3339Nano)
	wholeSum := hex.EncodeToString(whole.Sum(nil))
	if _, err := s.db.Exec(`UPDATE uploads SET state='completed', completed_at=?, updated_at=? WHERE id=? AND state='merging'`,
		nowStr, nowStr, uploadID); err != nil {
		slog.Error("mark completed", "upload", uploadID, "err", err)
		return
	}
	// 整文件 hash 存 detail 列复用? 不 — 存 upload_chunks 之外单独字段会破坏 schema,
	// MVP 记审计日志即可(DESISIONS H/Q4: 完整性审计用, 不用于秒传)。
	if targetExisted {
		slog.Info("upload overwrite merged", "upload", uploadID, "path", u.TargetPath, "sha256", wholeSum, "size", u.TotalSize, "old_size", oldSize)
	} else {
		slog.Info("upload merged", "upload", uploadID, "path", u.TargetPath, "sha256", wholeSum, "size", u.TotalSize)
	}
	// 2026-12-13: 成功终态进 audit(老大要求 — size+sha256 全量留痕可考古对账)。
	// 2026-12-21: 显式覆盖时追加 overwrite=1 与 old_size(旧文件取证线索)。
	detail := fmt.Sprintf("size=%d, sha256=%s", u.TotalSize, wholeSum)
	if targetExisted {
		detail += fmt.Sprintf(", overwrite=1, old_size=%d", oldSize)
	}
	s.mergeAudit(u.UserID, "upload_merge_success", u.TargetPath, detail, true)
}

// WaitMerge 等待所有后台合并 goroutine 收尾(测试/优雅退出用)。
// 非阻塞语义: 每次调用最多等 timeout; 无在途合并时立即返回。
func (s *UploadService) WaitMerge(timeout time.Duration) {
	deadline := time.After(timeout)
	for {
		select {
		case <-s.mergeDone:
			continue
		case <-deadline:
			return
		}
	}
}

// Abort 显式放弃上传(删分片+标 aborted)。
// merging 中的上传不允许 abort(后台合并正在跑, 删分片会拼出坏文件);
// merge_failed 的允许 abort(分片保留着, 清掉)。
// 2026-12-11 review P0: userID 归属校验 — 非属主不得删别人的分片。
func (s *UploadService) Abort(userID, uploadID string) error {
	u, err := s.loadUpload(uploadID)
	if err != nil {
		return err
	}
	if err := s.checkOwnership(u, userID); err != nil {
		return err
	}
	if u.State == "merging" {
		return fmt.Errorf("%w: merge in progress, retry later", ErrUploadNotComplete)
	}
	if u.State != "uploading" && u.State != "merge_failed" {
		return fmt.Errorf("%w: state=%s", ErrUploadNotComplete, u.State)
	}
	_ = os.RemoveAll(filepath.Join(s.uploadsDir, uploadID))
	nowStr := s.now().UTC().Format(time.RFC3339Nano)
	_, err = s.db.Exec(`UPDATE uploads SET state='aborted', updated_at=? WHERE id=? AND state IN ('uploading','merge_failed')`, nowStr, uploadID)
	return err
}

// PurgeExpired TTL 清理: updated_at(最后一片到达时间)早于 now-TTL 的 uploading 上传
// → 删分片目录 + 标 expired。返回清理数量。
// merging/merge_failed 不清理: merging 是后台合并进行中(删分片拼出坏文件),
// merge_failed 保留分片等用户重试或显式 abort(2026-12-09 review 修复)。
func (s *UploadService) PurgeExpired() (int, error) {
	cutoff := s.now().Add(-TTLDuration).UTC().Format(time.RFC3339Nano)
	rows, err := s.db.Query(`SELECT id FROM uploads WHERE state='uploading' AND updated_at < ?`, cutoff)
	if err != nil {
		return 0, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	nowStr := s.now().UTC().Format(time.RFC3339Nano)
	n := 0
	for _, id := range ids {
		_ = os.RemoveAll(filepath.Join(s.uploadsDir, id))
		res, err := s.db.Exec(`UPDATE uploads SET state='expired', updated_at=? WHERE id=? AND state='uploading'`, nowStr, id)
		if err == nil {
			if aff, _ := res.RowsAffected(); aff > 0 {
				n++
			}
		}
	}
	return n, nil
}

// HasActiveUploadOnPath 该路径是否有活跃上传(download/mkdir/rename/delete 要查)。
func (s *UploadService) HasActiveUploadOnPath(shareID, targetPath string) bool {
	return s.anyActiveUploadOnPath(shareID, targetPath) != nil
}

// ---- 内部 ----

func (s *UploadService) getActiveUpload(shareID, userID, targetPath string) (*UploadInfo, error) {
	var id string
	err := s.db.QueryRow(`SELECT id FROM uploads WHERE share_id=? AND user_id=? AND target_path=? AND state='uploading'`,
		shareID, userID, targetPath).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return s.loadUpload(id)
}

func (s *UploadService) anyActiveUploadOnPath(shareID, targetPath string) *UploadInfo {
	var id string
	err := s.db.QueryRow(`SELECT id FROM uploads WHERE share_id=? AND target_path=? AND state='uploading' LIMIT 1`,
		shareID, targetPath).Scan(&id)
	if err != nil {
		return nil
	}
	u, err := s.loadUpload(id)
	if err != nil {
		return nil
	}
	return u
}

func (s *UploadService) loadUpload(id string) (*UploadInfo, error) {
	var u UploadInfo
	var totalSize, chunkSize int64
	var ow int
	err := s.db.QueryRow(`SELECT id,share_id,user_id,target_path,total_size,chunk_size,chunk_count,state,overwrite,created_at,updated_at
		FROM uploads WHERE id=?`, id).Scan(&u.UploadID, &u.ShareID, &u.UserID, &u.TargetPath, &totalSize, &chunkSize,
		&u.ChunkCount, &u.State, &ow, &u.CreatedAt, &u.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrUploadNotFound
	}
	if err != nil {
		return nil, err
	}
	u.TotalSize = totalSize
	u.ChunkSize = chunkSize
	u.Overwrite = ow != 0

	rows, err := s.db.Query(`SELECT chunk_index FROM upload_chunks WHERE upload_id=? ORDER BY chunk_index`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	received := map[int]bool{}
	for rows.Next() {
		var i int
		if err := rows.Scan(&i); err != nil {
			return nil, err
		}
		received[i] = true
	}
	// 修复(2026-12-09 上传卡 0/1 片): 初始化为空 slice 而非 nil,
	// 保证 JSON 序列化成 [] 而不是 null(前端 for..of null 会 TypeError)。
	u.Received = []int{}
	u.Missing = []int{}
	for i := 0; i < u.ChunkCount; i++ {
		if received[i] {
			u.Received = append(u.Received, i)
		} else {
			u.Missing = append(u.Missing, i)
		}
	}
	sort.Ints(u.Received)
	sort.Ints(u.Missing)
	return &u, nil
}

func (s *UploadService) checkWriteAccess(userID, shareID, userPath string) (*model.Share, error) {
	ok, err := s.accessRepo.CanWrite(userID, shareID, userPath)
	if err != nil {
		return nil, fmt.Errorf("check access: %w", err)
	}
	if !ok {
		return nil, ErrForbidden
	}
	return s.shareRepo.GetByID(shareID)
}