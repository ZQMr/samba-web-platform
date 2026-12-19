import { useEffect, useState } from 'react'
import { api, ShareView } from '../lib/api'
import { useAuth } from '../lib/auth'
import { getViewMode, setViewMode, ViewMode } from '../lib/view'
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

  return (
    <div className="min-h-screen bg-base-100">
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

      <main className="mx-auto max-w-7xl px-4 py-6 md:px-6">
        {/* 视图切换工具条(2026-12-19): 标题右侧, 两个图标按钮, 当前模式高亮 */}
        <div className="mb-4 flex items-center justify-between gap-2">
          <div className="text-sm opacity-60">
            {view === 'grid' ? '网格视图' : '列表视图'} · {shares.length} 个共享
          </div>
          <div className="flex shrink-0 items-center gap-1" role="group" aria-label="视图切换">
            <button
              onClick={() => switchView('grid')}
              className={`btn btn-sm gap-1 whitespace-nowrap ${view === 'grid' ? 'btn-primary' : 'btn-ghost'}`}
              aria-label="网格视图"
              aria-pressed={view === 'grid'}
              title="网格视图"
            >
              <Icon name="grid" className="h-4 w-4" />
              <span className="hidden whitespace-nowrap sm:inline">网格</span>
            </button>
            <button
              onClick={() => switchView('list')}
              className={`btn btn-sm gap-1 whitespace-nowrap ${view === 'list' ? 'btn-primary' : 'btn-ghost'}`}
              aria-label="列表视图"
              aria-pressed={view === 'list'}
              title="列表视图"
            >
              <Icon name="list" className="h-4 w-4" />
              <span className="hidden whitespace-nowrap sm:inline">列表</span>
            </button>
          </div>
        </div>
        {loading && (
          <div className="flex items-center justify-center gap-2 py-12 opacity-60">
            <span className="loading loading-spinner loading-sm"></span>
            加载中…
          </div>
        )}
        {error && (
          <div className="alert alert-error mb-4 text-sm">
            <span className="break-all">{error}</span>
          </div>
        )}
        {!loading && !error && shares.length === 0 && (
          <div className="py-12 text-center opacity-60">
            <Icon name="server" className="mx-auto mb-2 h-8 w-8" />
            暂无可见共享
          </div>
        )}
        {/* 视觉返工(2026-12-16): 窄列单排 → 响应式网格(1/2/3 列), 卡片层次重做 */}
        {/* 视图切换(2026-12-19): grid=现有卡片网格; list=一行一个横条铺满容器 */}
        <div className={view === 'grid' ? 'grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-3' : 'flex flex-col gap-3'}>
          {shares.map((s) => (
            view === 'grid' ? (
            <div
              key={s.share_id}
              className="flex flex-col rounded-xl border border-base-200 bg-base-100 p-4 shadow-sm transition hover:border-base-300"
            >
              {/* 顶部: 图标+名称 + 状态/权限徽章 */}
              <div className="flex items-start justify-between gap-2">
                <div className="flex min-w-0 items-center gap-2">
                  <span className="flex h-9 w-9 shrink-0 items-center justify-center rounded-lg bg-base-200 text-primary">
                    <Icon name="server" className="h-4.5 w-4.5" />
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
                    <span className="badge badge-ghost badge-sm whitespace-nowrap">只读</span>
                  )}
                  {!s.read_only && !s.can_write && s.online && (
                    <span
                      className="badge badge-warning badge-outline badge-sm whitespace-nowrap"
                      title="共享可浏览但当前账号无写权限"
                    >
                      只读(无写权限)
                    </span>
                  )}
                  {/* 在线状态: 圆点 + 文字(在线=绿点, 离线=红点) */}
                  <span
                    className={`badge badge-sm gap-1 whitespace-nowrap ${
                      s.online ? 'badge-success badge-outline' : 'badge-error badge-outline'
                    }`}
                  >
                    <span
                      className={`inline-block h-1.5 w-1.5 rounded-full ${s.online ? 'bg-success' : 'bg-error'}`}
                    />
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

              {/* 底部: 主按钮(右对齐, 克制 indigo) */}
              <div className="mt-3 flex justify-end border-t border-base-200 pt-3">
                {s.online ? (
                  <button
                    onClick={() => (window.location.href = `/files/${s.share_id}`)}
                    className="btn btn-primary btn-sm whitespace-nowrap"
                  >
                    浏览文件
                  </button>
                ) : (
                  <button className="btn btn-ghost btn-sm whitespace-nowrap" disabled>
                    不可用
                  </button>
                )}
              </div>
            </div>
            ) : (
            /* list 横条: 左图标+名称+路径 | 中状态徽章 | 右容量条+浏览按钮; 窄屏自动堆叠 */
            <div
              key={s.share_id}
              className="flex flex-col gap-3 rounded-xl border border-base-200 bg-base-100 p-4 shadow-sm transition hover:border-base-300 md:flex-row md:items-center md:gap-4"
            >
              {/* 左: 图标 + 名称 + 挂载路径 */}
              <div className="flex min-w-0 items-center gap-3 md:w-64 md:shrink-0">
                <span className="flex h-9 w-9 shrink-0 items-center justify-center rounded-lg bg-base-200 text-primary">
                  <Icon name="server" className="h-4.5 w-4.5" />
                </span>
                <div className="min-w-0">
                  <div className="truncate font-medium" title={s.name}>{s.name}</div>
                  <div className="truncate text-xs opacity-60" title={`${s.share_id} · ${s.mount_point}`}>
                    {s.share_id} · {s.mount_point}
                  </div>
                </div>
              </div>

              {/* 中: 状态/权限徽章 */}
              <div className="flex shrink-0 flex-wrap items-center gap-1 md:w-40">
                {s.read_only && (
                  <span className="badge badge-ghost badge-sm whitespace-nowrap">只读</span>
                )}
                {!s.read_only && !s.can_write && s.online && (
                  <span
                    className="badge badge-warning badge-outline badge-sm whitespace-nowrap"
                    title="共享可浏览但当前账号无写权限"
                  >
                    只读(无写权限)
                  </span>
                )}
                <span
                  className={`badge badge-sm gap-1 whitespace-nowrap ${
                    s.online ? 'badge-success badge-outline' : 'badge-error badge-outline'
                  }`}
                >
                  <span
                    className={`inline-block h-1.5 w-1.5 rounded-full ${s.online ? 'bg-success' : 'bg-error'}`}
                  />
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
                    className="btn btn-primary btn-sm shrink-0 whitespace-nowrap"
                  >
                    浏览文件
                  </button>
                ) : (
                  <button className="btn btn-ghost btn-sm shrink-0 whitespace-nowrap" disabled>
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
