// components/Modal.tsx — 全站统一弹窗基础组件(2026-12-16 换肤轮 FE-M1/FE-DUP4)。
//
// 三退路保证: ① 标题栏 ✕ 按钮 ② 点遮罩 ③ 按 ESC。
// (children 内部仍可自带取消/提交按钮, 不强制。)
// 布局保证: max-h 内部滚动 + w-full max-w-* 375px 不溢出。
// dismissible=false 用于"强制改密"这类只有登出出口的弹窗:
// 遮罩/ESC/✕ 全部失效, 只留 children 里的登出按钮。

import { useEffect } from 'react'
import type { ReactNode } from 'react'

interface Props {
  title: ReactNode
  onClose: () => void
  children: ReactNode
  /** 宽度档: sm=窄表单 / md=标准 / lg=预览 */
  size?: 'sm' | 'md' | 'lg'
  /** 是否允许遮罩/ESC/✕ 关闭(强制改密弹窗传 false) */
  dismissible?: boolean
}

const SIZE_CLS: Record<NonNullable<Props['size']>, string> = {
  sm: 'max-w-sm',
  md: 'max-w-md',
  lg: 'max-w-4xl',
}

export default function Modal({ title, onClose, children, size = 'md', dismissible = true }: Props) {
  // ESC 关闭(fail-safe: dismissible=false 时不挂监听)
  useEffect(() => {
    if (!dismissible) return
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [onClose, dismissible])

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black bg-opacity-40 p-3 md:p-4"
      onClick={dismissible ? onClose : undefined}
    >
      <div
        className={`max-h-[85vh] w-full ${SIZE_CLS[size]} flex flex-col overflow-hidden rounded-lg bg-base-100 shadow-xl`}
        onClick={(e) => e.stopPropagation()}
      >
        <div className="flex shrink-0 items-center justify-between gap-2 border-b border-base-200 px-4 py-3 md:px-6">
          <h3 className="min-w-0 break-all text-lg font-bold">{title}</h3>
          {dismissible && (
            <button
              onClick={onClose}
              className="btn btn-ghost btn-sm btn-circle shrink-0"
              title="关闭 (Esc)"
              aria-label="关闭"
            >
              ✕
            </button>
          )}
        </div>
        <div className="min-h-0 flex-1 overflow-y-auto p-4 md:p-6">{children}</div>
      </div>
    </div>
  )
}
