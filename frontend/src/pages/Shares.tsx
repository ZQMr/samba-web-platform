import { useEffect, useState } from 'react'
import { api, ShareView } from '../lib/api'
import { useAuth } from '../lib/auth'
import AppHeader from '../components/AppHeader'
import CapacityBar from '../components/CapacityBar'
import ChangePasswordModal from '../components/ChangePasswordModal'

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
  const { user, refresh } = useAuth()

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
    <div className="min-h-screen bg-gray-50">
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

      <main className="mx-auto max-w-3xl p-4 md:p-6">
        {loading && <div className="text-gray-500">加载中…</div>}
        {error && <div className="rounded bg-red-50 px-4 py-3 text-red-600">{error}</div>}
        {!loading && !error && shares.length === 0 && (
          <div className="text-gray-500">暂无可见共享</div>
        )}
        <div className="space-y-3">
          {shares.map((s) => (
            <div key={s.share_id} className="rounded-lg bg-white p-4 shadow-sm">
              {/* 移动端改造: flex-wrap 允许徽章组换行堆叠; min-w-0 防长路径撑破 */}
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="min-w-0 flex-1 basis-full sm:basis-auto">
                  <div className="break-all font-medium">{s.name}</div>
                  <div className="break-all text-sm text-gray-500">
                    {s.share_id} · {s.mount_point}
                  </div>
                </div>
              <div className="flex flex-wrap items-center gap-2">
                {s.read_only && (
                  <span className="whitespace-nowrap rounded bg-gray-100 px-2 py-1 text-xs text-gray-600">只读</span>
                )}
                {!s.read_only && !s.can_write && s.online && (
                  <span className="whitespace-nowrap rounded bg-amber-100 px-2 py-1 text-xs text-amber-700" title="共享可浏览但当前账号无写权限">只读(无写权限)</span>
                )}
                <span
                  className={`whitespace-nowrap rounded px-2 py-1 text-xs ${
                    s.online ? 'bg-green-100 text-green-700' : 'bg-red-100 text-red-700'
                  }`}
                >
                  {s.online ? '在线' : '离线'}
                </span>
                {s.online && (
                  <button
                    onClick={() => window.location.href = `/files/${s.share_id}`}
                    className="shrink-0 whitespace-nowrap rounded bg-blue-600 px-3 py-1 text-sm text-white hover:bg-blue-700"
                  >
                    浏览文件
                  </button>
                )}
                </div>
              </div>
              {s.online && s.disk_usage && (
                <div className="mt-3">
                  <CapacityBar usage={s.disk_usage} />
                </div>
              )}
            </div>
          ))}
        </div>
      </main>
    </div>
  )
}