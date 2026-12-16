import { DiskUsage } from '../lib/api'

// 容量格式化: B/KB/MB/GB/TB, 1 位小数
export function formatBytes(bytes: number): string {
  if (bytes <= 0) return '0 B'
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  const i = Math.min(Math.floor(Math.log(bytes) / Math.log(1024)), units.length - 1)
  return (bytes / Math.pow(1024, i)).toFixed(i > 0 ? 1 : 0) + ' ' + units[i]
}

interface Props {
  usage?: DiskUsage
  compact?: boolean
}

// 共享容量进度条: 总/已用/剩余 + 百分比色条(绿<70% 黄<90% 红>=90%)
export default function CapacityBar({ usage, compact }: Props) {
  if (!usage || usage.total_bytes <= 0) return null
  // review 修复(2026-12-16): pct 钳制到 0~100 — used>total(底层统计异常)时
  // 进度条不再超 100%, 百分比不再显示 (105%) 这类越界值。
  const rawPct = (usage.used_bytes / usage.total_bytes) * 100
  const pct = Math.min(100, Math.max(0, Math.round(rawPct)))
  const color = pct >= 90 ? 'bg-red-500' : pct >= 70 ? 'bg-yellow-500' : 'bg-green-500'
  const textColor = pct >= 90 ? 'text-red-600' : pct >= 70 ? 'text-yellow-600' : 'text-gray-500'

  if (compact) {
    return (
      <div className="flex items-center gap-2" title={`总 ${formatBytes(usage.total_bytes)} / 已用 ${formatBytes(usage.used_bytes)} / 剩余 ${formatBytes(usage.free_bytes)}`}>
        <div className="h-1.5 w-16 overflow-hidden rounded-full bg-gray-200">
          <div className={`h-full ${color}`} style={{ width: `${pct}%` }} />
        </div>
        <span className={`text-xs ${textColor}`}>剩 {formatBytes(usage.free_bytes)}</span>
      </div>
    )
  }

  return (
    <div className="w-full">
      <div className="mb-1 flex flex-wrap items-center justify-between gap-x-2 text-xs">
        <span className={`whitespace-nowrap ${textColor}`}>
          已用 {formatBytes(usage.used_bytes)} / {formatBytes(usage.total_bytes)} ({pct}%)
        </span>
        <span className={`whitespace-nowrap ${textColor}`}>剩余 {formatBytes(usage.free_bytes)}</span>
      </div>
      <div className="h-2 w-full overflow-hidden rounded-full bg-gray-200">
        <div className={`h-full ${color}`} style={{ width: `${pct}%` }} />
      </div>
    </div>
  )
}
