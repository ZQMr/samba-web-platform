// Package operator 系统操作层: 挂载点探测等需要操作系统能力的操作。
// 与业务逻辑隔离, 便于 mock 测试。
package operator

import (
	"bufio"
	"context"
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

// probeUsage 执行一次带超时的 statfs 容量采集(与 probe 同样的僵死防护)。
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
		ch <- result{&model.DiskUsage{TotalBytes: total, UsedBytes: used, FreeBytes: int64(st.Bavail) * size}}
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