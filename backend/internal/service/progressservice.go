// progressservice.go — 网页播放进度记忆/断点续播(2026-12-16)。
//
// 设计(老大派单 12-16):
//   - 只服务网页端 <video>/<audio> 播放; 本地播放 M3U / 下载不追踪;
//   - 按用户隔离: playback_progress 主键 (user_id, share_id, file_path),
//     不同用户各自进度, 同一文件互不影响;
//   - file_path 存共享内规范化相对路径(无首斜杠, 与 trash/transfer 约定一致);
//   - 权限: GET/PUT 都要求 RBAC 读权限(CanRead 带 userPath, 目录级 ACL,
//     fail-closed) — 只读用户也可记录播放进度, 不要求 can_write;
//   - 路径安全: 一律 fsafe.ResolvePath(防穿越/符号链接逃逸), 文件必须存在
//     且不是目录; 回收站(.trash)与 ..swp-tmp- 临时文件拒绝(与下载通道同语义);
//   - 高频写入: 不写审计日志(防刷爆 audit 通道), 只记错误日志;
//   - 播完重置: duration>0 且 position >= duration*0.95 时删除进度行
//     (下次打开从头播, 不会停在结尾); PUT position=0 同样删行。
package service

import (
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/lang/samba-web-platform/backend/internal/fsafe"
	"github.com/lang/samba-web-platform/backend/internal/util"
)

// 播放进度相关错误(handler 映射状态码, 不许落 500)。
var (
	// ErrProgressInvalid 参数非法: position/duration 为负、position 超出
	// duration 容差过多、path 为空 → 400。
	ErrProgressInvalid = errors.New("invalid playback progress")
)

// progressToleranceSec position 允许超出 duration 的容差(秒)。
// 播放器浮点误差/结尾对齐可能让 position 略超 duration, 容差内钳制入库。
const progressToleranceSec = 5.0

// ProgressDoneRatio 播放完成判定: position >= duration*ratio 视为播完,
// 删除进度行(下次从头播)。
const ProgressDoneRatio = 0.95

// PlaybackProgress 单个文件的网页播放进度(API 输出)。
type PlaybackProgress struct {
	PositionSec float64 `json:"position_sec"`
	DurationSec float64 `json:"duration_sec"`
}

// ProgressService 播放进度服务。DB 直连模式与 TrashService 一致。
type ProgressService struct {
	db         *sql.DB
	shareRepo  ShareGetter
	accessRepo ReadChecker
}

// NewProgressService 创建播放进度服务。
func NewProgressService(db *sql.DB, shareRepo ShareGetter, accessRepo ReadChecker) *ProgressService {
	return &ProgressService{db: db, shareRepo: shareRepo, accessRepo: accessRepo}
}

// normalizeProgressPath 规范化用户提供的相对路径作为存储键。
// 只做两件事: ① 去首尾空白; ② 空/纯根路径拒绝(400)。
// **不做 Clean、不啃 ".." 组件** — 路径安全判定(穿越/绝对路径/符号链接逃逸)
// 一律交给下游 fsafe.ResolvePath 与 CanRead(→ 403), 与 files/download 通道
// 的 path 契约保持一致(path.Clean 会把 ../x 啃成 x, 反而绕过 fsafe 防线)。
// 存储键的等价写法收敛由 Save 入口的 path.Clean 副本处理(仅用于 DB 键,
// 不用于安全判定)。
func normalizeProgressPath(userPath string) (string, error) {
	t := strings.TrimSpace(userPath)
	if t == "" {
		return "", fmt.Errorf("%w: empty path", ErrProgressInvalid)
	}
	if t == "/" || t == "." {
		return "", fmt.Errorf("%w: invalid path: %q", ErrProgressInvalid, userPath)
	}
	return t, nil
}

// storageKey 把规范化路径转成 DB 存储键: Clean 收敛等价写法("./a//b"→"a/b"),
// 只用于键, 不用于安全判定(安全判定在 resolveProgressTarget 走 fsafe)。
func storageKey(normPath string) string {
	c := path.Clean(normPath)
	if c == "." || c == "/" {
		return normPath
	}
	return c
}

// resolveProgressTarget 权限 + 路径安全解析的公共核心(GET/PUT 共用):
//  1. CanRead(RBAC + 目录级 ACL, fail-closed) — 只读用户也可记进度;
//  2. 取共享元数据(挂载点);
//  3. fsafe.ResolvePath 防穿越/符号链接逃逸;
//  4. 文件必须存在且不是目录;
//  5. .trash 内 / ..swp-tmp- 前缀 → 404(与下载通道同语义, 不泄露存在性)。
// 返回规范化存储键(无首斜杠)与存在性校验通过的路径。
func (s *ProgressService) resolveProgressTarget(userID, shareID, userPath string) (string, error) {
	key, err := normalizeProgressPath(userPath)
	if err != nil {
		return "", err
	}
	// CanRead 用原始路径(RBAC+ACL 层自带 .. / 绝对路径拒绝语义)
	ok, err := s.accessRepo.CanRead(userID, shareID, key)
	if err != nil {
		return "", fmt.Errorf("check access: %w", err)
	}
	if !ok {
		return "", ErrForbidden
	}
	share, err := s.shareRepo.GetByID(shareID)
	if err != nil {
		return "", fmt.Errorf("get share: %w", err)
	}
	// fsafe.ResolvePath 是防穿越/符号链接逃逸的唯一安全判定(.. 组件在此被拒)
	absPath, err := fsafe.ResolvePath(share.MountPoint, key)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(absPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", ErrNotFound
		}
		if isPermissionErr(err) {
			return "", fmt.Errorf("%w: stat file: %v", ErrPermission, err)
		}
		return "", fmt.Errorf("stat file: %w", err)
	}
	if info.IsDir() {
		return "", ErrIsDir
	}
	// 回收站内实体不是用户资产, 不许记进度(与下载通道同语义 → 404)
	if hasTrashComponent(share.MountPoint, absPath) {
		return "", fmt.Errorf("%w: %q", ErrNotFound, key)
	}
	if hasTmpComponent(share.MountPoint, absPath) || strings.HasPrefix(filepath.Base(key), tmpPrefix) {
		return "", fmt.Errorf("%w: %q", ErrTmpFile, key)
	}
	// 安全判定全部通过后才收敛存储键(Clean 等价写法, 仅用于 DB 键)
	return storageKey(key), nil
}

// Get 读取某文件的网页播放进度。无记录返回 0/0。
// userID/shareID/userPath 全部走 resolveProgressTarget 的安全链。
func (s *ProgressService) Get(userID, shareID, userPath string) (PlaybackProgress, error) {
	key, err := s.resolveProgressTarget(userID, shareID, userPath)
	if err != nil {
		return PlaybackProgress{}, err
	}
	var p PlaybackProgress
	err = s.db.QueryRow(
		`SELECT position_sec, duration_sec FROM playback_progress
		 WHERE user_id=? AND share_id=? AND file_path=?`,
		userID, shareID, key).Scan(&p.PositionSec, &p.DurationSec)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return PlaybackProgress{}, nil // 无记录 = 0/0, 不是错误
		}
		return PlaybackProgress{}, fmt.Errorf("query progress: %w", err)
	}
	return p, nil
}

// Save 保存(或播完重置)某文件的网页播放进度, upsert 语义。
//   - position/duration < 0 → ErrProgressInvalid(400);
//   - duration > 0 且 position > duration+容差 → ErrProgressInvalid(400);
//   - duration > 0 且 position >= duration*ProgressDoneRatio → 视为播完,
//     删除进度行(下次从头播), 返回 nil;
//   - position == 0 → 删除进度行(从头播放语义), 返回 nil;
//   - 其余 → upsert(position 钳制到 duration 内, 若有 duration)。
// 高频接口: 不写审计日志。
func (s *ProgressService) Save(userID, shareID, userPath string, position, duration float64) error {
	if position < 0 || duration < 0 {
		return fmt.Errorf("%w: position and duration must be >= 0", ErrProgressInvalid)
	}
	key, err := s.resolveProgressTarget(userID, shareID, userPath)
	if err != nil {
		return err
	}
	if duration > 0 && position > duration+progressToleranceSec {
		return fmt.Errorf("%w: position %v far exceeds duration %v", ErrProgressInvalid, position, duration)
	}
	now := util.FmtTime(time.Now())

	// 播完 / 从头播放 → 删除进度行(不留陈旧记录)
	if position == 0 || (duration > 0 && position >= duration*ProgressDoneRatio) {
		if _, err := s.db.Exec(
			`DELETE FROM playback_progress WHERE user_id=? AND share_id=? AND file_path=?`,
			userID, shareID, key); err != nil {
			return fmt.Errorf("delete progress: %w", err)
		}
		return nil
	}

	// 钳制: duration 已知且 position 略超(容差内)时压回 duration
	if duration > 0 && position > duration {
		position = duration
	}

	_, err = s.db.Exec(
		`INSERT INTO playback_progress(user_id, share_id, file_path, position_sec, duration_sec, updated_at)
		 VALUES(?,?,?,?,?,?)
		 ON CONFLICT(user_id, share_id, file_path) DO UPDATE SET
		   position_sec=excluded.position_sec,
		   duration_sec=excluded.duration_sec,
		   updated_at=excluded.updated_at`,
		userID, shareID, key, position, duration, now)
	if err != nil {
		return fmt.Errorf("upsert progress: %w", err)
	}
	return nil
}

// Delete 删除某文件的进度行(幂等: 无行不报错)。权限/路径校验同 Get。
func (s *ProgressService) Delete(userID, shareID, userPath string) error {
	key, err := s.resolveProgressTarget(userID, shareID, userPath)
	if err != nil {
		return err
	}
	if _, err := s.db.Exec(
		`DELETE FROM playback_progress WHERE user_id=? AND share_id=? AND file_path=?`,
		userID, shareID, key); err != nil {
		return fmt.Errorf("delete progress: %w", err)
	}
	return nil
}
