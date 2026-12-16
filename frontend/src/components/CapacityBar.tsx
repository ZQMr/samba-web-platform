import { DiskUsage } from '../lib/api'
import { formatBytes } from '../lib/format'

// CapacityBar — 共享容量进度条(2026-12-16 视觉返工): 复用 lib/format 的
// formatBytes(FE-DUP1 统一), 阈值色 emerald(<70) / amber(<90) / rose(>=90),
// 细进度条(h-1.5), 轨道用 base-200 与卡片融合。
export { formatBytes }

interface Props {
  usage?: DiskUsage
  compact?: boolean
}

// 共享容量进度条: 总/已用/剩余 + 百分比色条(emerald<70% amber<90% rose>=90%)
export default function CapacityBar({ usage, compact }: Props) {
  if (!usage || usage.total_bytes <= 0) return null
  // review 修复(2026-12-16): pct 钳制到 0~100 — used>total(底层统计异常)时
  // 进度条不再超 100%, 百分比不再显示 (105%) 这类越界值。
  const rawPct = (usage.used_bytes / usage.total_bytes) * 100
  const pct = Math.min(100, Math.max(0, Math.round(rawPct)))
  // 阈值色(新主题语义色: success=emerald / warning=amber / error=rose)
  const color = pct >= 90 ? 'bg-error' : pct >= 70 ? 'bg-warning' : 'bg-success'
  const textColor = pct >= 90 ? 'text-error' : pct >= 70 ? 'text-warning' : 'opacity-60'

  if (compact) {
    return (
      <div className="flex items-center gap-2" title={`总 ${formatBytes(usage.total_bytes)} / 已用 ${formatBytes(usage.used_bytes)} / 剩余 ${formatBytes(usage.free_bytes)}`}>
        <div className="h-1.5 w-16 overflow-hidden rounded-full bg-base-200">
          <div className={`h-full ${color}`} style={{ width: `${pct}%` }} />
        </div>
        <span className={`whitespace-nowrap text-xs ${textColor}`}>剩 {formatBytes(usage.free_bytes)}</span>
      </div>
    )
  }

  return (
    <div className="w-full">
      <div className="mb-1.5 flex flex-wrap items-center justify-between gap-x-2 text-xs">
        <span className={`whitespace-nowrap ${textColor}`}>
          已用 {formatBytes(usage.used_bytes)} / {formatBytes(usage.total_bytes)} ({pct}%)
        </span>
        <span className={`whitespace-nowrap ${textColor}`}>剩余 {formatBytes(usage.free_bytes)}</span>
      </div>
      <div className="h-1.5 w-full overflow-hidden rounded-full bg-base-200">
        <div className={`h-full rounded-full ${color}`} style={{ width: `${pct}%` }} />
      </div>
    </div>
  )
}
