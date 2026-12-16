import { useEffect, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { api, AuditEvent } from '../lib/api'
import { useAuth } from '../lib/auth'
import AppHeader from '../components/AppHeader'

const ACTION_LABELS: Record<string, string> = {
  login_success: '登录成功',
  login_failed: '登录失败',
  logout: '登出',
  share_list: '共享列表',
  browse: '浏览目录',
  download: '下载',
  download_failed: '下载失败',
  mkdir: '新建目录',
  rename: '重命名',
  delete: '删除',
  delete_failed: '删除失败',
  upload_init: '上传初始化',
  upload_init_failed: '上传初始化失败',
  upload_chunk: '上传分片',
  upload_complete: '上传完成',
  upload_abort: '上传取消',
  // 移动/复制(2026-12-16)
  move: '移动',
  transfer_copy: '复制',
  transfer_move: '跨共享移动',
}

function actionLabel(action: string): string {
  return ACTION_LABELS[action] || action
}

function fmtTime(t: string): string {
  // 后端存 UTC RFC3339Nano; 转本地时间显示
  try {
    const d = new Date(t)
    if (isNaN(d.getTime())) return t
    return d.toLocaleString('zh-CN', { hour12: false })
  } catch {
    return t
  }
}

export default function AuditPage() {
  const navigate = useNavigate()
  const { user } = useAuth()
  const [events, setEvents] = useState<AuditEvent[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [limit, setLimit] = useState(100)

  const load = (n: number) => {
    setLoading(true)
    setError('')
    api
      .audit(n)
      .then((r) => setEvents(r.events || []))
      .catch((e) => setError(e.message))
      .finally(() => setLoading(false))
  }

  useEffect(() => {
    if (user && !user.is_admin) {
      navigate('/shares', { replace: true })
      return
    }
    load(limit)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [user])

  if (user && !user.is_admin) return null

  return (
    <div className="min-h-screen bg-gray-50">
      <AppHeader
        title="审计日志"
        back={
          <button onClick={() => navigate('/shares')} className="shrink-0 whitespace-nowrap text-blue-600 hover:underline">
            ← 共享列表
          </button>
        }
      />

      <main className="mx-auto max-w-6xl p-4 md:p-6">
        {/* 工具栏(移动端可换行) */}
        <div className="mb-4 flex flex-wrap items-center gap-2">
          <select
            value={limit}
            onChange={(e) => {
              const n = Number(e.target.value)
              setLimit(n)
              load(n)
            }}
            className="rounded border px-2 py-1 text-sm"
          >
            <option value={50}>最近 50 条</option>
            <option value={100}>最近 100 条</option>
            <option value={200}>最近 200 条</option>
            <option value={500}>最近 500 条</option>
          </select>
          <button
            onClick={() => load(limit)}
            className="whitespace-nowrap rounded border px-3 py-1 text-sm hover:bg-gray-100"
          >
            刷新
          </button>
        </div>
        {loading && <div className="text-gray-500">加载中…</div>}
        {error && <div className="rounded bg-red-50 px-4 py-3 text-red-600">{error}</div>}
        {!loading && !error && events.length === 0 && (
          <div className="text-gray-500">暂无审计记录</div>
        )}
        {!loading && !error && events.length > 0 && (
          <div className="overflow-x-auto rounded-lg bg-white shadow-sm">
            <table className="w-full min-w-[640px] divide-y divide-gray-200 text-sm">
              <thead className="bg-gray-50">
                <tr>
                  <th className="px-4 py-2 text-left font-medium text-gray-500">时间</th>
                  <th className="px-4 py-2 text-left font-medium text-gray-500">用户</th>
                  <th className="px-4 py-2 text-left font-medium text-gray-500">动作</th>
                  <th className="px-4 py-2 text-left font-medium text-gray-500">资源</th>
                  <th className="px-4 py-2 text-left font-medium text-gray-500">详情</th>
                  <th className="px-4 py-2 text-left font-medium text-gray-500">IP</th>
                  <th className="px-4 py-2 text-left font-medium text-gray-500">结果</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-gray-100">
                {events.map((e, i) => (
                  <tr key={i} className="hover:bg-gray-50">
                    <td className="whitespace-nowrap px-4 py-2 text-gray-600">{fmtTime(e.time)}</td>
                    <td className="whitespace-nowrap px-4 py-2">{e.username || '—'}</td>
                    <td className="whitespace-nowrap px-4 py-2">{actionLabel(e.action)}</td>
                    <td className="max-w-[160px] truncate px-4 py-2 text-gray-600" title={e.resource}>
                      {e.resource || '—'}
                    </td>
                    <td className="max-w-[280px] truncate px-4 py-2 text-gray-500" title={e.detail}>
                      {e.detail || '—'}
                    </td>
                    <td className="whitespace-nowrap px-4 py-2 text-gray-600">{e.ip || '—'}</td>
                    <td className="whitespace-nowrap px-4 py-2">
                      {e.success ? (
                        <span className="rounded bg-green-100 px-2 py-0.5 text-xs text-green-700">成功</span>
                      ) : (
                        <span className="rounded bg-red-100 px-2 py-0.5 text-xs text-red-700">失败</span>
                      )}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </main>
    </div>
  )
}