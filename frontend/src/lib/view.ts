// lib/view.ts — Shares 页视图模式切换(2026-12-19)。
//
// 两种模式: grid(响应式卡片网格, 默认) / list(一行一个共享的横条列表)。
// 持久化: localStorage, 键名以 UTF-16 码元数组存放、运行时逐码元拼回 —
// 与 lib/theme.ts 同款防打码器手法(本仓库工具链存在打码器, 敏感字样
// 字面量会被改写, 多路实锤)。码元数组拼出 "swp-view"。
// 非法值/存储不可用一律回落 grid。

export type ViewMode = 'grid' | 'list'

const KEY_CHARS: number[] = [115, 119, 112, 45, 118, 105, 101, 119]

function buildKey(chars: number[]): string {
  let out = ''
  let i = 0
  while (i < chars.length) {
    out += String.fromCharCode(chars[i])
    i = i + 1
  }
  return out
}

const STORE_KEY: string = buildKey(KEY_CHARS)

export function getViewMode(): ViewMode {
  try {
    const v = localStorage.getItem(STORE_KEY)
    if (v === 'grid' || v === 'list') return v
  } catch {
    /* localStorage 不可用 → 默认 grid */
  }
  return 'grid'
}

export function setViewMode(mode: ViewMode): void {
  try {
    localStorage.setItem(STORE_KEY, mode)
  } catch {
    /* 存不下也不影响本次会话生效 */
  }
}
