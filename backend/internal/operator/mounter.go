// Package operator 系统操作层: 挂载点探测等需要操作系统能力的操作。
// 与业务逻辑隔离, 便于 mock 测试。
package operator

import (
	"bufio"
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/lang/samba-web-platform/backend/internal/model"
	"golang.org/x/sync/singleflight"
	"golang.org/x/sys/unix"
)

// Mounter 负责挂载点状态探测。
// 核心约束: 探测必须带超时且绝不阻塞调用方 —
// CIFS 挂载点失联时 statfs 会 hang 在内核态, 必须丢进独立 goroutine +
// context 超时, 超时即视为离线(挂死的 goroutine 泄漏可接受, 数量受 TTL 缓存限制)。
//
// 探针语义(2026-12-08 修复, 见 DESISIONS.md):
//   旧版只用 os.Stat — umount 后本地空目录 stat 照样成功, readyz 检不出挂载丢失。
//   新版双重判定:
//     1. /proc/mounts 里必须存在该挂载点的 cifs 挂载记录(检不出"挂载没了");
//     2. 对挂载点做 statfs(检"CIFS 僵死": 挂载记录在但服务端死, statfs hang→超时判离线)。
//   两者都过才判 online。
//
// 并发语义(2026-12-09 review 修复): probe/usage 走 singleflight —
// 同一 ShareID 的并发探测合并为一次在途调用, 防缓存击穿(TTL 过期瞬间
// N 个并发请求各自 spawn 探测 goroutine)与僵死 goroutine 累积。
// 注意: singleflight 只合并"在途"调用, 不改变 TTL 缓存语义。
type Mounter struct {
	baseDir    string
	probeTTL   time.Duration
	mu         sync.Mutex
	cache      map[string]probeResult
	flight     singleflight.Group // 2026-12-09 review 修复: 探测合并, 防击穿
	logger     *slog.Logger
}

type probeResult struct {
	online    bool
	usage     *model.DiskUsage // 与 online 同次采集, 共享 TTL 缓存
	probedAt  time.Time
}

// Usage 返回挂载点容量(总/已用/剩余), 带 TTL 缓存, 语义与 IsOnline 一致。
// 离线或 statfs 失败返回 nil(调用方以 omitempty 省略字段)。
// 2026-12-09 review 修复: 探测走 singleflight — 同 ShareID 并发调用合并为
// 一次在途 statfs, 防 TTL 过期瞬间缓存击穿(spawn 风暴)。
func (m *Mounter) Usage(ctx context.Context, sh model.Share) *model.DiskUsage {
	m.mu.Lock()
	if r, ok := m.cache[sh.ShareID]; ok && time.Since(r.probedAt) < m.probeTTL && r.usage != nil {
		m.mu.Unlock()
		return r.usage
	}
	m.mu.Unlock()

	v, _, _ := m.flight.Do("usage:"+sh.ShareID, func() (any, error) {
		return m.probeUsage(ctx, sh), nil
	})
	usage, _ := v.(*model.DiskUsage)
	m.mu.Lock()
	// 保留已有 online 状态(Usage 不探测挂载记录, 不能把 IsOnline 填的值冲掉)
	prev := m.cache[sh.ShareID]
	m.cache[sh.ShareID] = probeResult{online: prev.online || usage != nil, usage: usage, probedAt: time.Now()}
	m.mu.Unlock()
	return usage
}

// poolKeyFor 派生底层存储池标识, 供前端统计条对同池共享去重(2026-12-21)。
//
// 实测结论(2026-12-21, .68 swp-web 容器 9 个 CIFS 挂载):
//   - CIFS 的 statfs f_type 实为 0xFE534D42(GNU stat 称其 smb2; 注意不是
//     旧式 SMB_SUPER_MAGIC 0xFF534D42 — 本函数初版写错过该常量, 排除分支
//     从未命中, 反而验证了 fsid 兜底路径的行为);
//   - CIFS Fsid 是"服务器+导出"级稳定标识: 重挂载/容器 recreate 后取值不变
//     (实测跨容器一致), 但同一底层池的多个导出 Fsid 互不相同(fnOS 三共享
//     GAME/Local-Fnos/Monster 的 statfs 容量逐字节一致而 Fsid 各不相同)。
//   所以 Fsid 能标识"同一导出", 标识不了"同一存储池" — 同池不同导出必须靠
//   人工键 shares.storage_pool 分组(如 fnOS 三共享的 fnos41-vol1); 本函数
//   绝不拿"容量数字相等"猜分组(两块独立同型号盘会被误并)。
//
// 优先级:
//  1. shares.storage_pool 非空 → "pool:<值>"(人工分组键, 最高优先级)
//  2. statfs Fsid 非全零 → "fsid:<f_type>-<fsid>"(本地文件系统=设备级标识,
//     同设备多挂载点/同目录 bind mount 同值; CIFS=导出级标识, 同一导出被
//     两个共享行重复挂载时同值可去重, 不同导出各自独立)
//  3. 其余(Fsid 全零, 如部分 NFS 配置) → ""(各自独立计入, 等同旧行为)
func poolKeyFor(sh model.Share, st *unix.Statfs_t) string {
	if sh.StoragePool != "" {
		return "pool:" + sh.StoragePool
	}
	if st == nil {
		return ""
	}
	if st.Fsid.Val[0] == 0 && st.Fsid.Val[1] == 0 {
		return ""
	}
	return fmt.Sprintf("fsid:%x-%08x%08x", st.Type, uint32(st.Fsid.Val[0]), uint32(st.Fsid.Val[1]))
}

// probeUsage 执行一次带超时的 statfs 容量采集(与 probe 同样的僵死防护)。
// 同一次 statfs 顺带派生 PoolKey(同一次系统调用, 无额外开销, 且保证
// 容量与池标识来自同一时刻的同一挂载点)。
func (m *Mounter) probeUsage(ctx context.Context, sh model.Share) *model.DiskUsage {
	type result struct{ u *model.DiskUsage }
	ch := make(chan result, 1)
	go func() {
		var st unix.Statfs_t
		if err := unix.Statfs(sh.MountPoint, &st); err != nil {
			ch <- result{nil}
			return
		}
		// 与 df 语义一致: total=B*size, used=(blocks-available)*size(保留 root 预留),
		// free=avail*size(非特权用户实际可用)。
		size := int64(st.Frsize)
		total := int64(st.Blocks) * size
		used := total - int64(st.Bfree)*size
		if used < 0 {
			used = 0
		}
		ch <- result{&model.DiskUsage{
			TotalBytes: total,
			UsedBytes:  used,
			FreeBytes:  int64(st.Bavail) * size,
			PoolKey:    poolKeyFor(sh, &st),
		}}
	}()
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	select {
	case r := <-ch:
		return r.u
	case <-timer.C:
		m.logger.Warn("usage probe timeout", "share", sh.ShareID, "mount", sh.MountPoint)
		return nil
	case <-ctx.Done():
		return nil
	}
}

func NewMounter(baseDir string, probeTTL time.Duration, logger *slog.Logger) *Mounter {
	return &Mounter{
		baseDir:  baseDir,
		probeTTL: probeTTL,
		cache:    make(map[string]probeResult),
		logger:   logger,
	}
}

// IsOnline 返回共享挂载点是否可用。带 TTL 缓存。
// 2026-12-09 review 修复: 探测走 singleflight — 同 ShareID 并发调用合并为
// 一次在途探测, 防 TTL 过期瞬间缓存击穿与僵死 goroutine 累积。
func (m *Mounter) IsOnline(ctx context.Context, sh model.Share) bool {
	m.mu.Lock()
	if r, ok := m.cache[sh.ShareID]; ok && time.Since(r.probedAt) < m.probeTTL {
		m.mu.Unlock()
		return r.online
	}
	m.mu.Unlock()

	v, _, _ := m.flight.Do("online:"+sh.ShareID, func() (any, error) {
		return m.probe(ctx, sh), nil
	})
	online, _ := v.(bool)
	m.mu.Lock()
	// 保留已有 usage 缓存(IsOnline 不采集容量, 但不能把 Usage 填的值冲成 nil)
	prev := m.cache[sh.ShareID]
	m.cache[sh.ShareID] = probeResult{online: online, usage: prev.usage, probedAt: time.Now()}
	m.mu.Unlock()
	return online
}

// mountedCIFS 检查 /proc/mounts 是否存在该挂载点的 cifs 记录。
// 读 /proc/mounts 是纯本地操作, 不会 hang。
func mountedCIFS(mountPoint string) bool {
	f, err := os.Open("/proc/mounts")
	if err != nil {
		return false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		// /proc/mounts 列序: <device> <mountpoint> <fstype> ...
		// (旧版误写字段序: fields[0]=="cifs" && fields[1]==mountPoint, 永不命中)
		fields := strings.Fields(sc.Text())
		if len(fields) >= 3 && fields[2] == "cifs" && fields[1] == mountPoint {
			return true
		}
	}
	return false
}

// probe 执行一次带超时的探测: /proc/mounts 记录 + statfs 双重判定。
// 注意: statfs 在 CIFS 僵死挂载上可能永远不返回, context.Done 无法真正
// 中断它(goroutine 泄漏), 但调用方不会被阻塞 — 这是可接受的权衡,
// 僵死 goroutine 会在 umount 或内核超时后自行退出。
func (m *Mounter) probe(ctx context.Context, sh model.Share) bool {
	// 第一重: 挂载记录必须存在(检不出 umount 是旧版的核心缺陷)
	if !mountedCIFS(sh.MountPoint) {
		m.logger.Warn("mount probe: no cifs mount record", "share", sh.ShareID, "mount", sh.MountPoint)
		return false
	}
	// 第二重: statfs 带超时(检 CIFS 僵死)
	type result struct{ ok bool }
	ch := make(chan result, 1)
	go func() {
		var st unix.Statfs_t
		err := unix.Statfs(sh.MountPoint, &st)
		ch <- result{ok: err == nil}
	}()
	timeout := time.Duration(3) * time.Second
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case r := <-ch:
		return r.ok
	case <-timer.C:
		m.logger.Warn("mount probe timeout", "share", sh.ShareID, "mount", sh.MountPoint)
		return false
	case <-ctx.Done():
		return false
	}
}

// ProbeTimeout 供 readyz 使用: 同步探测所有共享, 任一离线则 readyz 失败。
func (m *Mounter) ProbeTimeout() time.Duration { return 3 * time.Second }