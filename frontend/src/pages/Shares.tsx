import { useEffect, useMemo, useState } from 'react'
import { api, ShareView } from '../lib/api'
import { useAuth } from '../lib/auth'
import { getViewMode, setViewMode, ViewMode } from '../lib/view'
import { formatBytes } from '../lib/format'
import AppHeader from '../components/AppHeader'
import CapacityBar from '../components/CapacityBar'
import ChangePasswordModal from '../components/ChangePasswordModal'
import Icon from '../components/icons'

// 容量自动刷新(2026-12-13): 每 5s 拉轻量 /api/shares/usage, 只更新容量条数值。
// 静默容错: 失败不弹窗不打断操作, 下个周期自动重试; 卸载时 clearInterval。
export function useSharesUsagePolling(
  count: number,
  setShares: (updater: (prev: ShareView[]) => ShareView[]) => void,
) {
  useEffect(() => {
    if (count === 0) return
    const timer = setInterval(() => {
      api.sharesUsage()
        .then((r) => {
          setShares((prev) =>
            prev.map((s) => {
              const u = r.usages.find((x) => x.share_id === s.share_id)
              // 离线盘 usage=null: 保留旧值, 避免容量条闪没
              return u && u.disk_usage ? { ...s, disk_usage: u.disk_usage } : s
            }),
          )
        })
        .catch(() => {}) // 静默: 轮询失败不打扰用户
    }, 5000)
    return () => clearInterval(timer)
  }, [count, setShares])
}

export default function SharesPage() {
  const [shares, setShares] = useState<ShareView[]>([])
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(true)
  const [showChangePwd, setShowChangePwd] = useState(false)
  // 视图模式(2026-12-19): grid(默认)/list 横条, localStorage 持久化, 非法值回落 grid
  const [view, setView] = useState<ViewMode>(() => getViewMode())
  const { user, refresh } = useAuth()

  const switchView = (mode: ViewMode) => {
    setView(mode)
    setViewMode(mode)
  }

  // 默认密码强制修改(2026-12-11): must_change_password=1 → 进页面即弹改密框,
  // 不改完不消失(只能改密或登出)。
  const mustChange = !!user?.must_change_password

  // 强制改密: user.must_change_password 为真时自动弹出且不可关闭
  useEffect(() => {
    if (mustChange) setShowChangePwd(true)
  }, [mustChange])

  useEffect(() => {
    api
      .shares()
      .then((r) => setShares(r.shares))
      .catch((e) => setError(e.message))
      .finally(() => setLoading(false))
  }, [])

  // 容量条每 5s 自动刷新(2026-12-13): 平台外增删文件后无需手动刷新页面。
  useSharesUsagePolling(shares.length, setShares)

  // 轻量统计(纯前端汇总, 不新增后端): 在线数/总容量/已用/剩余。
  // disk_usage 为 null(离线盘)的跳过; 全 null 时 hasUsage=false, 容量显示 --。
  const stats = useMemo(() => {
    let online = 0
    let total = 0
    let used = 0
    let free = 0
    let hasUsage = false
    for (const s of shares) {
      if (s.online) online += 1
      const u = s.disk_usage
      if (u && u.total_bytes > 0) {
        hasUsage = true
        total += u.total_bytes
        used += u.used_bytes
        free += u.free_bytes
      }
    }
    return { online, total, used, free, hasUsage }
  }, [shares])

  return (
    <div className="shares-shell relative min-h-screen">
      <div className="shares-grid pointer-events-none absolute inset-0" aria-hidden="true" />
      <AppHeader title="共享列表" onChangePwd={() => setShowChangePwd(true)} />

      {/* 默认密码强制修改弹窗(不可取消, 只能改密或登出) */}
      {showChangePwd && (
        <ChangePasswordModal
          forced={mustChange}
          onDone={async () => {
            setShowChangePwd(false)
            // 🔴 兜底(2026-12-12 死循环弹窗修复): 改密成功后强制清本地用户缓存并
            // 重拉 /api/me — 若 refresh 失败或状态残留, 直接整页 reload 重新登录,
            // 绝不让旧的 must_change_password=true 卡在内存里反复弹窗。
            try {
              await refresh()
              const me = await api.me()
              if (me && me.must_change_password) {
                window.location.reload()
              }
            } catch {
              window.location.reload()
            }
          }}
          onCancel={() => { if (!mustChange) setShowChangePwd(false) }}
        />
      )}

      <main className="relative mx-auto max-w-7xl px-4 py-6 md:px-6">
        {/* 标题区 + 视图切换(分段控件) */}
        <div className="mb-4 flex flex-col gap-3 md:mb-5 md:flex-row md:items-end md:justify-between">
          <div className="min-w-0">
            <div className="flex items-center gap-2.5">
              <span className="shares-title-dot" aria-hidden="true" />
              <h2 className="whitespace-nowrap text-xl font-bold tracking-tight md:text-2xl">共享列表</h2>
            </div>
            <p className="mt-1.5 text-sm opacity-60">局域网存储概览 · 已连接 {shares.length} 个共享</p>
          </div>
          {/* 分段控件: 网格/列表; 切换走 switchView, 视图持久化行为不变 */}
          <div className="shares-seg shrink-0 self-start md:self-auto" role="group" aria-label="视图切换">
            <button
              onClick={() => switchView('grid')}
              className={`shares-seg-btn ${view === 'grid' ? 'shares-seg-btn-active' : ''}`}
              aria-label="网格视图"
              aria-pressed={view === 'grid'}
              title="网格视图"
            >
              <Icon name="grid" className="h-4 w-4" />
              <span className="hidden whitespace-nowrap sm:inline">网格</span>
            </button>
            <button
              onClick={() => switchView('list')}
              className={`shares-seg-btn ${view === 'list' ? 'shares-seg-btn-active' : ''}`}
              aria-label="列表视图"
              aria-pressed={view === 'list'}
              title="列表视图"
            >
              <Icon name="list" className="h-4 w-4" />
              <span className="hidden whitespace-nowrap sm:inline">列表</span>
            </button>
          </div>
        </div>

        {/* 轻量统计条(纯前端汇总, 不新增后端): 总数/在线/总容量/已用/剩余;
            disk_usage 为 null 的跳过, 全 null 时容量显示 -- */}
        {!loading && !error && shares.length > 0 && (
          <div className="shares-statbar mb-5">
            <div className="shares-statbar-cell">
              <span className="shares-statbar-label">共享总数</span>
              <span className="shares-statbar-value tabular-nums">{shares.length}</span>
            </div>
            <div className="shares-statbar-divider" aria-hidden="true" />
            <div className="shares-statbar-cell">
              <span className="shares-statbar-label">在线</span>
              <span className="shares-statbar-value tabular-nums">
                <span className={`mr-1.5 inline-block h-1.5 w-1.5 rounded-full align-middle ${stats.online > 0 ? 'bg-success' : 'bg-base-300'}`} />
                {stats.online} / {shares.length}
              </span>
            </div>
            {stats.hasUsage ? (
              <>
                <div className="shares-statbar-divider" aria-hidden="true" />
                <div className="shares-statbar-cell">
                  <span className="shares-statbar-label">总容量</span>
                  <span className="shares-statbar-value tabular-nums">{formatBytes(stats.total)}</span>
                </div>
                <div className="shares-statbar-divider" aria-hidden="true" />
                <div className="shares-statbar-cell">
                  <span className="shares-statbar-label">已用</span>
                  <span className="shares-statbar-value tabular-nums">{formatBytes(stats.used)}</span>
                </div>
                <div className="shares-statbar-divider" aria-hidden="true" />
                <div className="shares-statbar-cell">
                  <span className="shares-statbar-label">剩余</span>
                  <span className="shares-statbar-value tabular-nums">{formatBytes(stats.free)}</span>
                </div>
              </>
            ) : (
              <>
                <div className="shares-statbar-divider" aria-hidden="true" />
                <div className="shares-statbar-cell">
                  <span className="shares-statbar-label">容量</span>
                  <span className="shares-statbar-value tabular-nums">--</span>
                </div>
              </>
            )}
          </div>
        )}

        {loading && (
          <div className="shares-state">
            <span className="loading loading-spinner loading-sm"></span>
            加载中…
          </div>
        )}
        {error && (
          <div className="shares-error mb-4" role="alert">
            <span className="break-all">{error}</span>
          </div>
        )}
        {!loading && !error && shares.length === 0 && (
          <div className="shares-state">
            <Icon name="server" className="h-8 w-8" />
            暂无可见共享
          </div>
        )}

        {/* 网格(1/2/3 列) / 列表(横条) — 视图切换功能与持久化不变 */}
        <div className={view === 'grid' ? 'grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-3' : 'flex flex-col gap-3'}>
          {shares.map((s) => (
            view === 'grid' ? (
            <div key={s.share_id} className="shares-card flex flex-col p-4">
              {/* 顶部: 图标容器+名称 + 状态/权限 */}
              <div className="flex items-start justify-between gap-2">
                <div className="flex min-w-0 items-center gap-2.5">
                  <span className="shares-icon h-10 w-10">
                    <Icon name="database" className="h-5 w-5" />
                  </span>
                  <div className="min-w-0">
                    <div className="truncate font-medium" title={s.name}>{s.name}</div>
                    <div className="truncate text-xs opacity-60" title={`${s.share_id} · ${s.mount_point}`}>
                      {s.share_id} · {s.mount_point}
                    </div>
                  </div>
                </div>
                <div className="flex shrink-0 flex-wrap items-center justify-end gap-1">
                  {s.read_only && (
                    <span className="shares-tag">只读</span>
                  )}
                  {!s.read_only && !s.can_write && s.online && (
                    <span className="shares-tag shares-tag-warn" title="共享可浏览但当前账号无写权限">
                      只读(无写权限)
                    </span>
                  )}
                  <span className={`shares-status ${s.online ? 'shares-status-online' : 'shares-status-offline'}`}>
                    <span className="shares-status-dot" />
                    {s.online ? '在线' : '离线'}
                  </span>
                </div>
              </div>
              {/* 中部: 容量(在线且有用量时) */}
              <div className="mt-3 min-h-[3rem]">
                {s.online && s.disk_usage ? (
                  <CapacityBar usage={s.disk_usage} />
                ) : (
                  <div className="pt-1 text-xs opacity-50">
                    {s.online ? '容量信息获取中…' : '共享离线，容量未知'}
                  </div>
                )}
              </div>
              {/* 底部: 浏览按钮(主按钮降一级, 克制) */}
              <div className="shares-hr mt-3 flex justify-end pt-3">
                {s.online ? (
                  <button
                    onClick={() => (window.location.href = `/files/${s.share_id}`)}
                    className="shares-browse"
                  >
                    浏览文件
                  </button>
                ) : (
                  <button className="shares-browse-ghost" disabled>
                    不可用
                  </button>
                )}
              </div>
            </div>
            ) : (
            /* list 横条: 左图标+名称+路径 | 中状态/权限 | 右容量条+浏览按钮; 窄屏自动堆叠 */
            <div key={s.share_id} className="shares-card flex flex-col gap-3 p-4 md:flex-row md:items-center md:gap-4">
              {/* 左: 图标容器 + 名称 + 挂载路径 */}
              <div className="flex min-w-0 items-center gap-3 md:w-64 md:shrink-0">
                <span className="shares-icon h-10 w-10">
                  <Icon name="database" className="h-5 w-5" />
                </span>
                <div className="min-w-0">
                  <div className="truncate font-medium" title={s.name}>{s.name}</div>
                  <div className="truncate text-xs opacity-60" title={`${s.share_id} · ${s.mount_point}`}>
                    {s.share_id} · {s.mount_point}
                  </div>
                </div>
              </div>
              {/* 中: 状态/权限 */}
              <div className="flex shrink-0 flex-wrap items-center gap-1 md:w-40">
                {s.read_only && (
                  <span className="shares-tag">只读</span>
                )}
                {!s.read_only && !s.can_write && s.online && (
                  <span className="shares-tag shares-tag-warn" title="共享可浏览但当前账号无写权限">
                    只读(无写权限)
                  </span>
                )}
                <span className={`shares-status ${s.online ? 'shares-status-online' : 'shares-status-offline'}`}>
                  <span className="shares-status-dot" />
                  {s.online ? '在线' : '离线'}
                </span>
              </div>
              {/* 右: 容量条(占满剩余宽度) + 浏览按钮 */}
              <div className="flex min-w-0 flex-1 items-center gap-3">
                <div className="min-w-0 flex-1">
                  {s.online && s.disk_usage ? (
                    <CapacityBar usage={s.disk_usage} />
                  ) : (
                    <div className="text-xs opacity-50">
                      {s.online ? '容量信息获取中…' : '共享离线，容量未知'}
                    </div>
                  )}
                </div>
                {s.online ? (
                  <button
                    onClick={() => (window.location.href = `/files/${s.share_id}`)}
                    className="shares-browse"
                  >
                    浏览文件
                  </button>
                ) : (
                  <button className="shares-browse-ghost" disabled>
                    不可用
                  </button>
                )}
              </div>
            </div>
            )
          ))}
        </div>
      </main>
    </div>
  )
}
