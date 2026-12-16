// components/ThemeMenu.tsx — 主题切换菜单(2026-12-16 视觉返工)。
//
// 四个选项: 深色(business, 默认) / 浅色 / 更深(dark) / 跟随系统。
// synthwave 彩蛋已移除(验收反馈刺眼)。
// React state 控制开合 + document mousedown 点外关闭(不依赖 daisyUI
// dropdown 的 focus 语义, 移动端更稳)。选择写 localStorage, 生效值写
// <html data-theme>(见 lib/theme.ts)。

import { useEffect, useRef, useState } from 'react'
import { applyTheme, getThemeChoice } from '../lib/theme'
import type { ThemeChoice } from '../lib/theme'
import Icon from './icons'
import type { IconName } from './icons'

const OPTIONS: { value: ThemeChoice; label: string; icon: IconName }[] = [
  { value: 'business', label: '深色（默认）', icon: 'moon' },
  { value: 'light', label: '浅色', icon: 'sun' },
  { value: 'dark', label: '更深', icon: 'server' },
  { value: 'system', label: '跟随系统', icon: 'server' },
]

export default function ThemeMenu() {
  const [open, setOpen] = useState(false)
  const [choice, setChoice] = useState<ThemeChoice>(() => getThemeChoice())
  const ref = useRef<HTMLDivElement>(null)

  // 点外部关闭
  useEffect(() => {
    if (!open) return
    const onDown = (e: MouseEvent) => {
      if (ref.current && !ref.current.contains(e.target as Node)) setOpen(false)
    }
    document.addEventListener('mousedown', onDown)
    return () => document.removeEventListener('mousedown', onDown)
  }, [open])

  const pick = (v: ThemeChoice) => {
    applyTheme(v)
    setChoice(v)
    setOpen(false)
  }

  return (
    <div className="relative shrink-0" ref={ref}>
      <button
        onClick={() => setOpen(!open)}
        className="btn btn-ghost btn-sm btn-circle"
        title="主题"
        aria-label="主题"
        aria-expanded={open}
      >
        <Icon name={choice === 'light' ? 'sun' : 'moon'} className="h-4 w-4" />
      </button>
      {open && (
        <div className="absolute right-0 z-50 mt-1 w-44 rounded-lg border border-base-300 bg-base-200 p-1 shadow-lg">
          {OPTIONS.map((o) => (
            <button
              key={o.value}
              onClick={() => pick(o.value)}
              className={`flex w-full items-center gap-2 whitespace-nowrap rounded px-3 py-2 text-left text-sm hover:bg-base-300 ${
                choice === o.value ? 'font-semibold text-primary' : ''
              }`}
            >
              <Icon name={o.icon} className="h-4 w-4 shrink-0" />
              <span className="whitespace-nowrap">{o.label}</span>
            </button>
          ))}
        </div>
      )}
    </div>
  )
}
