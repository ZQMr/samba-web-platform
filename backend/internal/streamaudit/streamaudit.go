// Package streamaudit — 流媒体审计节流器(2026-12-21 新增)。
//
// 背景: 网页 <video>/<audio> 播放时浏览器按 Range 分段拉流, 同一路径一秒
// 内可产生多次下载接口请求; 每请求写一条审计会把日志刷爆(在线播放被记成
// 十几条"下载"的根因)。本包提供按 key 的时间窗去重: 窗口内重复请求不再
// 写审计, 窗口过期后允许再记一条。
//
// 设计约束:
//  1. 纯标准库(sync/time), 零外部依赖, 可独立单测(无需 CGO/数据库);
//  2. 并发安全: Range 请求天然并发, 所有读写持互斥锁;
//  3. 内存态, 重启即清空 — 节流状态丢失可接受, 绝不给审计库施压;
//  4. 只回答"这条要不要记", 不决定记什么 — 审计内容由调用方组装;
//  5. 只用于流媒体类动作(在线播放/直链拉流), 真正下载永不经过本包。
package streamaudit

import (
	"sync"
	"time"
)

// DefaultWindow 默认节流窗口: 同一 key 在 5 分钟内只放行(即只记)一条。
const DefaultWindow = 5 * time.Minute

// sweepThreshold map 条目数达到该阈值时触发惰性清理, 防长期运行无界增长。
const sweepThreshold = 4096

// Throttle 时间窗节流器(按 key 去重)。零值不可用, 必须经 New 构造。
type Throttle struct {
	mu     sync.Mutex
	window time.Duration
	last   map[string]time.Time
}

// New 构造节流器; window<=0 时回落 DefaultWindow。
func New(window time.Duration) *Throttle {
	if window <= 0 {
		window = DefaultWindow
	}
	return &Throttle{window: window, last: make(map[string]time.Time)}
}

// fallback 包级默认实例: 调用方未接线时的兜底, 防 nil panic。
var fallback = New(DefaultWindow)

// Fallback 返回包级默认节流器。
func Fallback() *Throttle { return fallback }

// Allow 判断 key 本次是否应写审计:
//   - 窗口外(含首次) → true 并锚定当前时间;
//   - 窗口内重复     → false(不写, 也不延长窗口);
//   - 窗口过期后再来 → true 并重新锚定(长播放每窗口最多再记一条)。
func (t *Throttle) Allow(key string, now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if prev, ok := t.last[key]; ok && now.Sub(prev) < t.window {
		return false
	}
	t.last[key] = now
	t.sweepLocked(now)
	return true
}

// sweepLocked 惰性清理过期条目(调用方必须已持锁)。
func (t *Throttle) sweepLocked(now time.Time) {
	if len(t.last) < sweepThreshold {
		return
	}
	cutoff := now.Add(-2 * t.window)
	for k, v := range t.last {
		if v.Before(cutoff) {
			delete(t.last, k)
		}
	}
}
