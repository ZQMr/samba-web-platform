import { useState } from 'react'
import { Link } from 'react-router-dom'
import { useAuth, roleLabel } from '../lib/auth'
import ThemeMenu from './ThemeMenu'
import Icon from './icons'

// AppHeader — 全站共用响应式顶栏(2026-12-16 视觉返工)。
// 全宽顶栏 + 微妙底边线 + 背景模糊; 内部内容与主体同宽(max-w-7xl)。
// 桌面端(md+)保持原横向布局, 入口图标化; 手机端(<md)折叠为汉堡抽屉,
// 条目横排且点击关闭 — md 断点逻辑不变。
// 所有按钮/链接强制 whitespace-nowrap, 杜绝单字竖排。
interface Props {
  title: string
  // 标题左侧的返回按钮(如"← 共享列表")
  back?: React.ReactNode
  // 标题右侧附加元素(如管理后台 Tab 切换)
  left?: React.ReactNode
  // 手机端抽屉里是否显示改密按钮(仅 Shares 页需要)
  onChangePwd?: () => void
  // 搜索入口的当前共享 ID(2026-12-21 文件名搜索): 传入(Files 页)时搜索页
  // 默认"仅当前共享"、可勾选切全局; 不传(Shares 等页)直接全局搜索。
  searchShareId?: string
}

export default function AppHeader({ title, back, left, onChangePwd, searchShareId }: Props) {
  const { user, logout } = useAuth()
  const [open, setOpen] = useState(false)

  const close = () => setOpen(false)

  // 搜索入口链接(2026-12-21): 带当前共享参数时搜索页默认限定该共享。
  const searchHref = searchShareId
    ? `/search?share=${encodeURIComponent(searchShareId)}`
    : '/search'

  // 抽屉内的通用条目样式(图标+文字横排)
  const itemCls =
    'flex w-full items-center gap-2 whitespace-nowrap rounded px-3 py-2 text-left text-sm hover:bg-base-200'

  return (
    <header className="shares-header sticky top-0 z-40">
      <div className="mx-auto flex max-w-7xl items-center justify-between gap-2 px-4 py-3 md:px-6 md:py-4">
        {/* 左: 返回按钮 + 标题 + 附加元素 */}
        <div className="flex min-w-0 items-center gap-2 md:gap-4">
          {back}
          <h1 className="whitespace-nowrap text-lg font-bold md:text-xl">{title}</h1>
          {left && <div className="flex min-w-0 flex-wrap items-center gap-2 md:gap-4">{left}</div>}
        </div>

        {/* 右(桌面端): 图标化入口 */}
        {/* flex-wrap(2026-12-21 搜索轮): 窄桌面宽度(768~1279)下入口自动换行,
            杜绝横向溢出(该区间基线本已挤压溢出, 搜索入口再加一员); ≥1280
            单行排布行为不变, 手机端 md:hidden 抽屉布局不受影响。 */}
        <div className="hidden flex-wrap items-center gap-1 md:flex">
          {/* 搜索(2026-12-21): 图标按钮省横向空间, 全页面登录后可见 */}
          <Link to={searchHref} className="btn btn-ghost btn-sm" title="搜索文件/目录" aria-label="搜索">
            <Icon name="search" className="h-4 w-4" />
          </Link>
          <Link to="/trash" className="btn btn-ghost btn-sm gap-1" title="回收站">
            <Icon name="trash" className="h-4 w-4" />
            <span className="whitespace-nowrap text-sm">回收站</span>
          </Link>
          {user?.is_admin && (
            <Link to="/admin" className="btn btn-ghost btn-sm gap-1" title="管理后台">
              <Icon name="shield" className="h-4 w-4" />
              <span className="whitespace-nowrap text-sm">管理后台</span>
            </Link>
          )}
          {user?.is_admin && (
            <Link to="/audit" className="btn btn-ghost btn-sm gap-1" title="审计日志">
              <Icon name="clipboard" className="h-4 w-4" />
              <span className="whitespace-nowrap text-sm">审计日志</span>
            </Link>
          )}
          {user?.ip && (
            <span
              className="badge badge-ghost badge-sm whitespace-nowrap"
              title="你的访问 IP(登录时记录)"
            >
              IP {user.ip}
            </span>
          )}
          <span className="whitespace-nowrap text-sm">
            {user?.username}
            <span className="badge badge-primary badge-sm ml-1 whitespace-nowrap" title="当前角色">
              {roleLabel(user ?? null)}
            </span>
          </span>
          <ThemeMenu />
          {onChangePwd && (
            <button
              onClick={onChangePwd}
              className="btn btn-ghost btn-sm gap-1"
              title="修改密码"
            >
              <Icon name="key" className="h-4 w-4" />
              <span className="whitespace-nowrap">改密</span>
            </button>
          )}
          <button onClick={logout} className="btn btn-ghost btn-sm gap-1" title="退出登录">
            <Icon name="logout" className="h-4 w-4" />
            <span className="whitespace-nowrap">退出</span>
          </button>
        </div>

        {/* 右(手机端): 主题切换 + 汉堡按钮 */}
        <div className="flex shrink-0 items-center gap-1 md:hidden">
          <ThemeMenu />
          <button
            onClick={() => setOpen(!open)}
            className="btn btn-ghost btn-sm gap-1 whitespace-nowrap"
            aria-label="菜单"
            aria-expanded={open}
          >
            <Icon name="menu" className="h-4 w-4" />
            菜单
          </button>
        </div>
      </div>

      {/* 手机端抽屉(条目横排, 点击即关) */}
      {open && (
        <div className="shares-drawer px-4 py-3 md:hidden">
          <nav className="flex flex-col gap-1">
            {/* 搜索入口(2026-12-21): 抽屉首项, 点击即关 */}
            <Link to={searchHref} onClick={close} className={itemCls}>
              <Icon name="search" className="h-4 w-4 shrink-0" />
              搜索
            </Link>
            <Link to="/shares" onClick={close} className={itemCls}>
              <Icon name="server" className="h-4 w-4 shrink-0" />
              共享列表
            </Link>
            <Link to="/trash" onClick={close} className={itemCls}>
              <Icon name="trash" className="h-4 w-4 shrink-0" />
              回收站
            </Link>
            {user?.is_admin && (
              <Link to="/admin" onClick={close} className={itemCls}>
                <Icon name="shield" className="h-4 w-4 shrink-0" />
                管理后台
              </Link>
            )}
            {user?.is_admin && (
              <Link to="/audit" onClick={close} className={itemCls}>
                <Icon name="clipboard" className="h-4 w-4 shrink-0" />
                审计日志
              </Link>
            )}
            {user?.ip && (
              <div className="whitespace-nowrap px-3 py-1 text-xs opacity-60" title="你的访问 IP(登录时记录)">
                IP {user.ip}
              </div>
            )}
            <div className="whitespace-nowrap px-3 py-1 text-sm">
              {user?.username}
              <span className="badge badge-primary badge-sm ml-1">{roleLabel(user ?? null)}</span>
            </div>
            {onChangePwd && (
              <button
                onClick={() => {
                  close()
                  onChangePwd()
                }}
                className={itemCls}
              >
                <Icon name="key" className="h-4 w-4 shrink-0" />
                改密
              </button>
            )}
            <button onClick={logout} className={itemCls}>
              <Icon name="logout" className="h-4 w-4 shrink-0" />
              退出
            </button>
          </nav>
        </div>
      )}
    </header>
  )
}
