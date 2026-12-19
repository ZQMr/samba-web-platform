import { DiskUsage } from '../lib/api'
import { formatBytes } from '../lib/format'

// CapacityBar — 共享容量进度条(2026-12-19 Shares 视觉统一轮升级):
// 复用 lib/format 的 formatBytes(FE-DUP1 统一); 阈值色 emerald(<70) /
// amber(<90) / rose(>=90) 改为「阈值色渐变填充」(从 72% 浓度渐变到全浓度),
// 颜色全部派生自 daisyUI 主题变量(--su/--wa/--er), 四主题自适应; 数字加
// tabular-nums 等宽防跳动; 轨道用主题文字色 12% 细条与玻璃卡片融合。
// 接口(usage/compact)与阈值语义完全不变, Files.tsx 共用安全。
export { formatBytes }

interface Props {
  usage?: DiskUsage
  compact?: boolean
}

// 阈值色渐变填充: emerald<70 / amber<90 / rose>=90(主题变量派生)
function fillGradient(pct: number): string {
  if (pct >= 90) return 'linear-gradient(90deg, oklch(var(--er) / 0.72), oklch(var(--er)))'
  if (pct >= 70) return 'linear-gradient(90deg, oklch(var(--wa) / 0.72), oklch(var(--wa)))'
  return 'linear-gradient(90deg, oklch(var(--su) / 0.72), oklch(var(--su)))'
}

// 共享容量进度条: 总/已用/剩余 + 百分比色条(emerald<70% amber<90% rose>=90%)
export default function CapacityBar({ usage, compact }: Props) {
  if (!usage || usage.total_bytes <= 0) return null
  // review 修复(2026-12-16): pct 钳制到 0~100 — used>total(底层统计异常)时
  // 进度条不再超 100%, 百分比不再显示 (105%) 这类越界值。
  const rawPct = (usage.used_bytes / usage.total_bytes) * 100
  const pct = Math.min(100, Math.max(0, Math.round(rawPct)))
  // 阈值文字色(新主题语义色: success=emerald / warning=amber / error=rose)
  const textColor = pct >= 90 ? 'text-error' : pct >= 70 ? 'text-warning' : 'opacity-60'
  const fill = fillGradient(pct)
  const track = { background: 'oklch(var(--bc) / 0.12)' }

  if (compact) {
    return (
      <div className="flex items-center gap-2" title={`总 ${formatBytes(usage.total_bytes)} / 已用 ${formatBytes(usage.used_bytes)} / 剩余 ${formatBytes(usage.free_bytes)}`}>
        <div className="h-1.5 w-16 overflow-hidden rounded-full" style={track}>
          <div className="h-full rounded-full" style={{ width: `${pct}%`, background: fill }} />
        </div>
        <span className={`whitespace-nowrap text-xs tabular-nums ${textColor}`}>剩 {formatBytes(usage.free_bytes)}</span>
      </div>
    )
  }

  return (
    <div className="w-full">
      <div className="mb-1.5 flex flex-wrap items-center justify-between gap-x-2 text-xs">
        <span className={`whitespace-nowrap tabular-nums ${textColor}`}>
          已用 {formatBytes(usage.used_bytes)} / {formatBytes(usage.total_bytes)} ({pct}%)
        </span>
        <span className={`whitespace-nowrap tabular-nums ${textColor}`}>剩余 {formatBytes(usage.free_bytes)}</span>
      </div>
      <div className="h-1.5 w-full overflow-hidden rounded-full" style={track}>
        <div className="h-full rounded-full" style={{ width: `${pct}%`, background: fill }} />
      </div>
    </div>
  )
}