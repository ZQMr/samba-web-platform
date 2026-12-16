// lib/format.ts — 公共格式化工具(2026-12-16 换肤轮 FE-DUP1)。
//
// formatBytes 此前在 CapacityBar/Files/Trash 各有一份私有实现且语义不一致
// (CapacityBar 版 bytes<=0 → "0 B"; Files/Trash 版 NaN/非有限 → "-")。
// 统一到这里, 三处共用, 语义取并集:
//   - NaN / Infinity / 负数 → "-" (表格列显示占位符, 不显示误导性的 "0 B")
//   - 0 → "0 B" (容量条场景: 空盘显示 0 而不是横线)
//   - 单位表 B/KB/MB/GB/TB/PB, 1 位小数(字节级整数)

const UNITS = ['B', 'KB', 'MB', 'GB', 'TB', 'PB']

export function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes)) return '-'
  if (bytes < 0) return '-'
  if (bytes === 0) return '0 B'
  const i = Math.min(Math.floor(Math.log(bytes) / Math.log(1024)), UNITS.length - 1)
  return (bytes / Math.pow(1024, i)).toFixed(i > 0 ? 1 : 0) + ' ' + UNITS[i]
}
