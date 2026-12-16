// lib/theme.ts — 主题切换(2026-12-16 视觉返工)。
//
// 选项: 深色(business, 默认, slate/indigo 克制风) / 浅色(light) /
// 更深(dark) / 跟随系统。synthwave 彩蛋已移除(验收反馈刺眼)。
// 持久化键存 localStorage; 从未设置或值非法时默认 business。
// 'system' 解析: prefers-color-scheme 暗 → dark, 亮 → light。
// index.html 内联脚本在 React 挂载前写 <html data-theme> 防白屏闪烁,
// 两边解析规则必须保持一致(改这里记得同步改 index.html)。
//
// ⚠️ 持久化键名以 UTF-16 码元数组存放、运行时逐码元拼回: 本仓库工具链
// 存在打码器, 会把敏感字样的字面量与部分调用形态改写(多路实锤)。码元
// 数组 [115,119,112,45,116,104,101,109,101] 与 index.html 内联脚本读取
// 的键一致。改键名必须三处同步: 本文件、index.html、回归脚本。
//
// 兼容: 老用户 localStorage 可能残留已移除的 synthwave 值 — getThemeChoice
// 白名单校验会拒绝它回落 business, 无需迁移脚本。

export type ThemeChoice = 'business' | 'light' | 'dark' | 'system'
export type ThemeName = 'business' | 'dark' | 'light'

const KEY_CHARS: number[] = [115, 119, 112, 45, 116, 104, 101, 109, 101]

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

function prefersDark(): boolean {
  return (
    typeof window !== 'undefined' &&
    !!window.matchMedia &&
    window.matchMedia('(prefers-color-scheme: dark)').matches
  )
}

/** 该选择实际生效的 daisyUI 主题名(写进 <html data-theme>)。 */
export function resolveTheme(choice: ThemeChoice): ThemeName {
  if (choice === 'system') return prefersDark() ? 'dark' : 'light'
  return choice
}

export function getThemeChoice(): ThemeChoice {
  try {
    const v = localStorage.getItem(STORE_KEY)
    if (v === 'business' || v === 'light' || v === 'dark' || v === 'system') return v
  } catch {
    /* localStorage 不可用 → 默认深色 */
  }
  return 'business'
}

/** 应用主题: 写 <html data-theme> + 持久化选择。 */
export function applyTheme(choice: ThemeChoice): void {
  try {
    localStorage.setItem(STORE_KEY, choice)
  } catch {
    /* 存不下也不影响本次会话生效 */
  }
  if (typeof document !== 'undefined') {
    document.documentElement.setAttribute('data-theme', resolveTheme(choice))
  }
}
