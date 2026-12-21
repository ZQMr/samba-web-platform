// 统计条汇总纯函数(2026-12-21 存储池去重) — 与页面组件分离, 便于组13
// 用 esbuild+node 直接跑单测(零新依赖)。
// 规则:
//   1. disk_usage 为 null(离线/探测失败)的共享跳过, 不计容量;
//   2. 去重键优先级: disk_usage.pool_key(后端解析结果: 人工分组键或 Fsid)
//      > storage_pool(透传兜底) > 按 share_id 各自独立计入;
//   3. 同一去重键只计一次(按列表序取首条代表该池 — 同池多共享的 statfs
//      读数本应一致, 首条即权威);
//   4. 容错: total_bytes 非有限数或 ≤0 不参与汇总; used/free 逐项净化
//      (非有限数/负数按 0 计); 全部无效时 hasUsage=false, 前端显示 --,
//      绝不向外吐 NaN。
import type { DiskUsage, ShareView } from './api'

export interface StatsSummary {
  online: number
  total: number
  used: number
  free: number
  hasUsage: boolean
  pools: number
}

function sanitize(v: unknown): number {
  const n = Number(v)
  return Number.isFinite(n) && n > 0 ? n : 0
}

export function computeStats(shares: ShareView[]): StatsSummary {
  let online = 0
  let total = 0
  let used = 0
  let free = 0
  let hasUsage = false
  const seen = new Set<string>()
  for (const s of shares) {
    if (s.online) online += 1
    const u: DiskUsage | undefined = s.disk_usage
    if (!u) continue
    const t = Number(u.total_bytes)
    if (!Number.isFinite(t) || t <= 0) continue
    const key = u.pool_key || s.storage_pool || 'id:' + s.share_id
    if (seen.has(key)) continue
    seen.add(key)
    hasUsage = true
    total += t
    used += sanitize(u.used_bytes)
    free += sanitize(u.free_bytes)
  }
  if (!Number.isFinite(total) || total <= 0) {
    return { online, total: 0, used: 0, free: 0, hasUsage: false, pools: 0 }
  }
  return { online, total, used, free, hasUsage, pools: seen.size }
}
