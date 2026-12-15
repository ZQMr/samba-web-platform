import { useState } from 'react'
import { Link } from 'react-router-dom'
import { useAuth, roleLabel } from '../lib/auth'

// AppHeader — 全站共用响应式顶栏(2026-12-16 移动端改造)。
// 桌面端(md+)保持原横向布局; 手机端(<md)折叠为汉堡菜单抽屉。
// 所有按钮/链接强制 whitespace-nowrap, 杜绝单字竖排。
interface Props {
  title: string
  // 标题左侧的返回按钮(如"← 共享列表")
  back?: React.ReactNode
  // 标题右侧附加元素(如管理后台 Tab 切换)
  left?: React.ReactNode
  // 手机端抽屉里是否显示改密按钮(仅 Shares 页需要)
  onChangePwd?: () => void
}

export default function AppHeader({ title, back, left, onChangePwd }: Props) {
  const { user, logout } = useAuth()
  const [open, setOpen] = useState(false)

  const close = () => setOpen(false)

  // 抽屉内的通用条目样式
  const itemCls =
    'block w-full whitespace-nowrap rounded px-3 py-2 text-left text-sm text-gray-700 hover:bg-gray-100'

  return (
    <header className="border-b bg-white">
      <div className="flex items-center justify-between gap-2 px-4 py-3 md:px-6 md:py-4">
        {/* 左: 返回按钮 + 标题 + 附加元素 */}
        <div className="flex min-w-0 items-center gap-2 md:gap-4">
          {back}
          <h1 className="whitespace-nowrap text-lg font-bold md:text-xl">{title}</h1>
          {left && <div className="flex min-w-0 flex-wrap items-center gap-2 md:gap-4">{left}</div>}
        </div>

        {/* 右(桌面端): 原有横向入口 */}
        <div className="hidden items-center gap-4 md:flex">
          <Link to="/trash" className="whitespace-nowrap text-sm text-blue-600 hover:underline">
            回收站
          </Link>
          {user?.is_admin && (
            <Link to="/admin" className="whitespace-nowrap text-sm text-blue-600 hover:underline">
              管理后台
            </Link>
          )}
          {user?.is_admin && (
            <Link to="/audit" className="whitespace-nowrap text-sm text-blue-600 hover:underline">
              审计日志
            </Link>
          )}
          {user?.ip && (
            <span
              className="whitespace-nowrap rounded bg-gray-100 px-2 py-1 text-xs text-gray-600"
              title="你的访问 IP(登录时记录)"
            >
              IP {user.ip}
            </span>
          )}
          <span className="whitespace-nowrap text-sm text-gray-700">
            {user?.username}
            <span
              className="ml-1 rounded bg-indigo-100 px-1.5 py-0.5 text-xs text-indigo-700"
              title="当前角色"
            >
              {roleLabel(user ?? null)}
            </span>
          </span>
          {onChangePwd && (
            <button
              onClick={onChangePwd}
              className="whitespace-nowrap rounded border px-3 py-1 text-sm hover:bg-gray-100"
              title="修改密码"
            >
              改密
            </button>
          )}
          <button
            onClick={logout}
            className="whitespace-nowrap rounded border px-3 py-1 text-sm hover:bg-gray-100"
          >
            退出
          </button>
        </div>

        {/* 右(手机端): 汉堡按钮 */}
        <button
          onClick={() => setOpen(!open)}
          className="whitespace-nowrap rounded border px-3 py-1.5 text-sm hover:bg-gray-100 md:hidden"
          aria-label="菜单"
          aria-expanded={open}
        >
          ☰ 菜单
        </button>
      </div>

      {/* 手机端抽屉 */}
      {open && (
        <div className="border-t bg-white px-4 py-3 md:hidden">
          <nav className="flex flex-col gap-1">
            <Link to="/shares" onClick={close} className={itemCls}>
              共享列表
            </Link>
            <Link to="/trash" onClick={close} className={itemCls}>
              回收站
            </Link>
            {user?.is_admin && (
              <Link to="/admin" onClick={close} className={itemCls}>
                管理后台
              </Link>
            )}
            {user?.is_admin && (
              <Link to="/audit" onClick={close} className={itemCls}>
                审计日志
              </Link>
            )}
            {user?.ip && (
              <div className="whitespace-nowrap px-3 py-1 text-xs text-gray-500" title="你的访问 IP(登录时记录)">
                IP {user.ip}
              </div>
            )}
            <div className="whitespace-nowrap px-3 py-1 text-sm text-gray-700">
              {user?.username}
              <span className="ml-1 rounded bg-indigo-100 px-1.5 py-0.5 text-xs text-indigo-700">
                {roleLabel(user ?? null)}
              </span>
            </div>
            {onChangePwd && (
              <button
                onClick={() => {
                  close()
                  onChangePwd()
                }}
                className={itemCls}
              >
                改密
              </button>
            )}
            <button onClick={logout} className={itemCls}>
              退出
            </button>
          </nav>
        </div>
      )}
    </header>
  )
}
