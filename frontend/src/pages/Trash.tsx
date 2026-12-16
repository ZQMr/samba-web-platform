// Trash.tsx — 回收站页面(Soft Delete, 2026-12-12; 2026-12-16 换肤)。
// 删除的文件先移入共享盘隐藏目录 .trash/(30 天自动清理), 这里支持恢复与彻底删除。
// 可见性由后端强制(本人删除的 + admin 看全部), 本页只是 UX 入口。
import { useCallback, useEffect, useState } from 'react'
import { api, type TrashItem } from '../lib/api'
import AppHeader from '../components/AppHeader'
import Modal from '../components/Modal'
import Icon from '../components/icons'
import { formatBytes } from '../lib/format'

export default function TrashPage() {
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

  // 2026-12-16 换肤: formatSize 私有实现删除, 统一走 lib/format(FE-DUP1)。

  const formatDate = (iso: string) => {
    const d = new Date(iso)
    return d.toLocaleString('zh-CN', { year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit' })
  }

  return (
    <div className="min-h-screen bg-base-100">
      <AppHeader title="回收站" />

      <main className="p-4 md:p-6">
        <p className="mb-4 text-sm opacity-60">
          删除的文件会先移入回收站(隐藏目录 .trash/), 保留 30 天后自动彻底清理。只有删除者本人和管理员能看到这些条目。
        </p>

        {error && (
          <div className="alert alert-error mb-4 text-sm"><span className="break-all">{error}</span></div>
        )}

        {loading ? (
          <div className="flex items-center justify-center gap-2 py-12 opacity-60">
            <span className="loading loading-spinner loading-sm"></span>
            加载中…
          </div>
        ) : items.length === 0 ? (
          <div className="py-12 text-center opacity-60">
            <Icon name="trash" className="mx-auto mb-2 h-8 w-8" />
            回收站是空的
          </div>
        ) : (
          <div className="overflow-x-auto rounded-lg border border-base-200 bg-base-100">
            <table className="table w-full min-w-[720px] text-sm">
              <thead>
                <tr>
                  <th className="whitespace-nowrap">文件名</th>
                  <th className="whitespace-nowrap">共享</th>
                  <th className="whitespace-nowrap">原目录</th>
                  <th className="whitespace-nowrap">类型</th>
                  <th className="whitespace-nowrap">大小</th>
                  <th className="whitespace-nowrap">删除时间</th>
                  <th className="whitespace-nowrap">操作</th>
                </tr>
              </thead>
              <tbody>
                {items.map((item) => {
                  const dir = item.original_path.includes('/')
                    ? item.original_path.slice(0, item.original_path.lastIndexOf('/'))
                    : '/'
                  return (
                    <tr key={item.id} className="hover:bg-base-200">
                      <td className="whitespace-nowrap py-2 font-mono">
                        {item.original_path.split('/').pop()}
                      </td>
                      <td className="whitespace-nowrap py-2">{item.share_id}</td>
                      <td className="whitespace-nowrap py-2 font-mono opacity-60">{dir}</td>
                      <td className="whitespace-nowrap py-2">{item.is_dir ? '目录' : '文件'}</td>
                      <td className="whitespace-nowrap py-2">{formatBytes(item.size)}</td>
                      <td className="whitespace-nowrap py-2 opacity-60">{formatDate(item.deleted_at)}</td>
                      <td className="py-2">
                        <div className="flex flex-nowrap gap-2">
                          <button
                            onClick={() => doRestore(item)}
                            disabled={busyId === item.id}
                            className="btn btn-xs gap-1 whitespace-nowrap border-info bg-transparent text-info hover:bg-info/10"
                          >
                            {busyId === item.id ? '处理中…' : '恢复'}
                          </button>
                          <button
                            onClick={() => setPurgeConfirm(item)}
                            disabled={busyId === item.id}
                            className="btn btn-xs whitespace-nowrap border-error bg-transparent text-error hover:bg-error/10"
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

      {/* 彻底删除二次确认(2026-12-16 迁统一 Modal: 三退路) */}
      {purgeConfirm && (
        <Modal title="确认彻底删除" onClose={() => setPurgeConfirm(null)} size="sm">
          <p className="mb-4 break-all text-sm opacity-70">
            <span className="font-mono font-medium">{purgeConfirm.original_path}</span>{' '}
            将被永久物理删除, <span className="text-error">无法恢复</span>。确定继续吗？
          </p>
          <div className="flex justify-end gap-2">
            <button
              onClick={() => setPurgeConfirm(null)}
              className="btn btn-sm whitespace-nowrap"
            >
              取消
            </button>
            <button
              onClick={doPurge}
              className="btn btn-error btn-sm whitespace-nowrap"
            >
              彻底删除
            </button>
          </div>
        </Modal>
      )}
    </div>
  )
}
