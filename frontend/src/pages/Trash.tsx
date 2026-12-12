// Trash.tsx — 回收站页面(Soft Delete, 2026-12-12)。
// 删除的文件先移入共享盘隐藏目录 .trash/(30 天自动清理), 这里支持恢复与彻底删除。
// 可见性由后端强制(本人删除的 + admin 看全部), 本页只是 UX 入口。
import { useCallback, useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { api, type TrashItem } from '../lib/api'
import { useAuth } from '../lib/auth'

export default function TrashPage() {
  const { user, logout } = useAuth()
  const [items, setItems] = useState<TrashItem[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [busyId, setBusyId] = useState<string | null>(null)
  const [purgeConfirm, setPurgeConfirm] = useState<TrashItem | null>(null)

  const csrfToken = useCallback(async () => (await api.csrf()).token, [])

  const refresh = useCallback(async () => {
    try {
      const res = await api.trashList()
      setItems(res.items || [])
      setError('')
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    } finally {
      setLoading(false)
    }
  }, [])

  useEffect(() => {
    refresh()
  }, [refresh])

  const doRestore = async (item: TrashItem) => {
    setBusyId(item.id)
    setError('')
    try {
      await api.trashRestore(item.id, await csrfToken())
      await refresh()
    } catch (e) {
      const err = e as Error & { status?: number }
      if (err.status === 409) {
        setError(`恢复失败: 原路径 ${item.original_path} 已被新文件占用, 请先移走占位文件`)
      } else if (err.status === 403) {
        setError(`恢复失败: 你对原目录已无写入权限(权限被回收或 ACL 收窄)`)
      } else {
        setError(`恢复失败: ${err.message}`)
      }
    } finally {
      setBusyId(null)
    }
  }

  const doPurge = async () => {
    if (!purgeConfirm) return
    const item = purgeConfirm
    setPurgeConfirm(null)
    setBusyId(item.id)
    setError('')
    try {
      await api.trashPurge(item.id, await csrfToken())
      await refresh()
    } catch (e) {
      setError(`彻底删除失败: ${e instanceof Error ? e.message : String(e)}`)
    } finally {
      setBusyId(null)
    }
  }

  const formatSize = (bytes: number) => {
    if (bytes === 0) return '-'
    const units = ['B', 'KB', 'MB', 'GB']
    const i = Math.floor(Math.log(bytes) / Math.log(1024))
    return (bytes / Math.pow(1024, i)).toFixed(i > 0 ? 1 : 0) + ' ' + units[i]
  }

  const formatDate = (iso: string) => {
    const d = new Date(iso)
    return d.toLocaleString('zh-CN', { year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit' })
  }

  return (
    <div className="min-h-screen bg-gray-50">
      <header className="flex items-center justify-between border-b bg-white px-6 py-4">
        <div className="flex items-center gap-4">
          <h1 className="text-xl font-bold">回收站</h1>
          <Link to="/shares" className="text-sm text-blue-600 hover:underline">
            ← 返回共享列表
          </Link>
        </div>
        <div className="flex items-center gap-4">
          <span className="text-sm text-gray-700">{user?.username}</span>
          <button onClick={logout} className="rounded border px-3 py-1 text-sm hover:bg-gray-100">
            退出
          </button>
        </div>
      </header>

      <main className="p-6">
        <p className="mb-4 text-sm text-gray-500">
          删除的文件会先移入回收站(隐藏目录 .trash/), 保留 30 天后自动彻底清理。只有删除者本人和管理员能看到这些条目。
        </p>

        {error && (
          <div className="mb-4 rounded bg-red-50 px-4 py-3 text-sm text-red-600">{error}</div>
        )}

        {loading ? (
          <div className="py-12 text-center text-gray-400">加载中…</div>
        ) : items.length === 0 ? (
          <div className="py-12 text-center text-gray-400">回收站是空的</div>
        ) : (
          <div className="overflow-x-auto rounded-lg border bg-white">
            <table className="w-full text-sm">
              <thead>
                <tr className="border-b bg-gray-50 text-left text-gray-500">
                  <th className="px-4 py-3 font-medium">文件名</th>
                  <th className="px-4 py-3 font-medium">共享</th>
                  <th className="px-4 py-3 font-medium">原目录</th>
                  <th className="px-4 py-3 font-medium">类型</th>
                  <th className="px-4 py-3 font-medium">大小</th>
                  <th className="px-4 py-3 font-medium">删除时间</th>
                  <th className="px-4 py-3 font-medium">操作</th>
                </tr>
              </thead>
              <tbody>
                {items.map((item) => {
                  const dir = item.original_path.includes('/')
                    ? item.original_path.slice(0, item.original_path.lastIndexOf('/'))
                    : '/'
                  return (
                    <tr key={item.id} className="border-b last:border-0 hover:bg-gray-50">
                      <td className="px-4 py-3 font-mono">
                        {item.original_path.split('/').pop()}
                      </td>
                      <td className="px-4 py-3">{item.share_id}</td>
                      <td className="px-4 py-3 font-mono text-gray-500">{dir}</td>
                      <td className="px-4 py-3">{item.is_dir ? '目录' : '文件'}</td>
                      <td className="px-4 py-3">{formatSize(item.size)}</td>
                      <td className="px-4 py-3 text-gray-500">{formatDate(item.deleted_at)}</td>
                      <td className="px-4 py-3">
                        <div className="flex gap-2">
                          <button
                            onClick={() => doRestore(item)}
                            disabled={busyId === item.id}
                            className="rounded border border-blue-300 px-3 py-1 text-blue-600 hover:bg-blue-50 disabled:opacity-50"
                          >
                            {busyId === item.id ? '处理中…' : '恢复'}
                          </button>
                          <button
                            onClick={() => setPurgeConfirm(item)}
                            disabled={busyId === item.id}
                            className="rounded border border-red-300 px-3 py-1 text-red-600 hover:bg-red-50 disabled:opacity-50"
                          >
                            彻底删除
                          </button>
                        </div>
                      </td>
                    </tr>
                  )
                })}
              </tbody>
            </table>
          </div>
        )}
      </main>

      {/* 彻底删除二次确认 */}
      {purgeConfirm && (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-black bg-opacity-40">
          <div className="w-96 rounded-lg bg-white p-6 shadow-xl">
            <h3 className="mb-2 text-lg font-bold">确认彻底删除</h3>
            <p className="mb-4 text-sm text-gray-600">
              <span className="font-mono font-medium">{purgeConfirm.original_path}</span>{' '}
              将被永久物理删除, <span className="text-red-600">无法恢复</span>。确定继续吗？
            </p>
            <div className="flex justify-end gap-2">
              <button
                onClick={() => setPurgeConfirm(null)}
                className="rounded border px-4 py-1.5 text-sm hover:bg-gray-100"
              >
                取消
              </button>
              <button
                onClick={doPurge}
                className="rounded bg-red-600 px-4 py-1.5 text-sm text-white hover:bg-red-700"
              >
                彻底删除
              </button>
            </div>
          </div>
        </div>
      )}
    </div>
  )
}