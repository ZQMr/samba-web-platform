import { useEffect, useRef, useState } from 'react'
import { api, FileEntry, ShareView, TransferTask } from '../lib/api'
import Modal from './Modal'
import Icon from './icons'

// MoveCopyModal — 移动/复制弹窗(2026-12-16; 换肤轮迁统一 Modal)。
//
// 流程:
//   1. 选模式(移动/复制)+ 目标共享(仅列出 can_write && online 的共享)
//      + 目标目录(目录选择器浏览 /api/shares/{id}/files, 或直接输入路径);
//   2. 提交: 同共享移动 → 后端同步 os.Rename 秒回; 复制/跨共享 → 202 任务;
//   3. 异步任务: 进度轮询(1.5s), 完成自动关闭并刷新源列表, 失败展示原因;
//   4. 冲突(409)/越权(403)/父目录缺失(400) 明确提示, 不静默覆盖;
//   5. 防自嵌: 目标是源目录本身或其子目录时禁用提交(后端同样 400 强制)。
//
// 弹窗外壳统一走 components/Modal(size=md): 三退路 + max-h 内滚 +
// 375px 不溢出; 目录选择用按钮列表不用表格, 长路径 break-all。

interface Props {
  srcShareId: string
  srcName: string
  srcPath: string // 源在共享内的相对路径
  isDir: boolean
  csrfToken: string
  onClose: () => void
  onDone: () => void // 同步移动成功/异步任务完成后刷新源列表
}

type Phase = 'form' | 'task'

export default function MoveCopyModal({ srcShareId, srcName, srcPath, isDir, csrfToken, onClose, onDone }: Props) {
  const [phase, setPhase] = useState<Phase>('form')
  const [mode, setMode] = useState<'move' | 'copy'>('move')
  const [shares, setShares] = useState<ShareView[]>([])
  const [dstShareId, setDstShareId] = useState(srcShareId)
  const [dstDir, setDstDir] = useState('') // 目标父目录(""=目标共享根)
  const [dstDirInput, setDstDirInput] = useState('')
  const [browsing, setBrowsing] = useState(false)
  const [browsePath, setBrowsePath] = useState('')
  const [browseEntries, setBrowseEntries] = useState<FileEntry[]>([])
  const [browseLoading, setBrowseLoading] = useState(false)
  const [browseError, setBrowseError] = useState('')
  const [submitting, setSubmitting] = useState(false)
  const [formError, setFormError] = useState('')
  const [task, setTask] = useState<TransferTask | null>(null)
  const pollRef = useRef<number | null>(null)

  // 可写共享列表(fail-closed: 拉取失败=空列表, 提交按钮禁用)
  useEffect(() => {
    api.shares()
      .then((r) => {
        const writable = r.shares.filter((s) => s.can_write && s.online)
        setShares(writable)
        if (!writable.some((s: ShareView) => s.share_id === srcShareId) && writable.length > 0) {
          setDstShareId(writable[0].share_id)
        }
      })
      .catch(() => setShares([]))
  }, [srcShareId])

  // 卸载时停轮询
  useEffect(() => () => { if (pollRef.current) window.clearInterval(pollRef.current) }, [])

  // 防自嵌(前端预判; 后端 400 强制): 目标父目录 == 源目录 或 位于其子树内
  const selfNest =
    isDir &&
    dstShareId === srcShareId &&
    (dstDir === srcPath || dstDir.startsWith(srcPath + '/'))

  const shareName = (id: string) => shares.find((s) => s.share_id === id)?.name || id

  // ---- 目录选择器 ----
  const openBrowser = () => {
    setBrowsing(true)
    setBrowseError('')
    loadBrowse(dstShareId, browsePath)
  }
  const loadBrowse = (shareId: string, p: string) => {
    setBrowseLoading(true)
    setBrowseError('')
    api
      .files(shareId, p)
      .then((r) => setBrowseEntries(r.entries.filter((e) => e.is_dir)))
      .catch((e) => {
        const err = e as { message?: string; status?: number }
        setBrowseError(`浏览失败 (${err.status ?? '?'}): ${err.message || ''}`)
        setBrowseEntries([])
      })
      .finally(() => setBrowseLoading(false))
  }
  const enterDir = (name: string) => {
    const np = browsePath ? `${browsePath}/${name}` : name
    setBrowsePath(np)
    loadBrowse(dstShareId, np)
  }
  const pickCurrent = () => {
    setDstDir(browsePath)
    setDstDirInput(browsePath)
    setBrowsing(false)
  }

  // ---- 提交 ----
  const submit = async () => {
    setSubmitting(true)
    setFormError('')
    try {
      const r = await api.transferStart(
        { mode, src_share_id: srcShareId, src_path: srcPath, dst_share_id: dstShareId, dst_dir: dstDir },
        csrfToken,
      )
      if (r.status === 'moved') {
        // 同共享移动: 同步完成
        onDone()
        onClose()
        return
      }
      // 异步任务(复制/跨共享移动)
      if (r.task) {
        setTask(r.task)
        setPhase('task')
        startPolling(r.task.id)
      } else {
        setFormError(' unexpected response (no task)')
      }
    } catch (e: unknown) {
      const err = e as { message?: string; status?: number }
      setFormError(mapTransferError(err.status ?? null, err.message || ''))
    } finally {
      setSubmitting(false)
    }
  }

  const startPolling = (id: string) => {
    if (pollRef.current) window.clearInterval(pollRef.current)
    pollRef.current = window.setInterval(async () => {
      try {
        const t = await api.transferGet(id)
        setTask(t)
        if (t.state === 'completed') {
          stopPolling()
          onDone()
          onClose()
        } else if (t.state === 'failed') {
          stopPolling() // 失败停轮询, 错误已在 task.error 展示
        }
      } catch {
        // 轮询偶发失败(网络抖动)不停, 继续等
      }
    }, 1500)
  }
  const stopPolling = () => {
    if (pollRef.current) {
      window.clearInterval(pollRef.current)
      pollRef.current = null
    }
  }

  const pct = task && task.bytes_total > 0
    ? Math.min(100, Math.round((task.bytes_done / task.bytes_total) * 100))
    : task && task.entries_total > 0
      ? Math.min(100, Math.round((task.entries_done / task.entries_total) * 100))
      : 0

  const titleNode = phase === 'form' ? (
    <span className="flex min-w-0 items-baseline gap-2">
      <span>{mode === 'move' ? '📦 移动' : '📋 复制'}</span>
      <span className="min-w-0 break-all font-mono text-sm font-normal opacity-60">{srcName}</span>
    </span>
  ) : (
    <>
      {task?.state === 'running' && '⏳ 传输中'}
      {task?.state === 'completed' && '✅ 完成'}
      {task?.state === 'failed' && '❌ 失败'}
    </>
  )

  return (
    <Modal title={titleNode} onClose={onClose} size="md">
      {phase === 'form' ? (
        <>
          {/* 模式切换 */}
          <div className="mb-3 flex gap-2">
            <button
              onClick={() => setMode('move')}
              className={`btn btn-sm flex-1 whitespace-nowrap ${mode === 'move' ? 'btn-primary' : ''}`}
            >
              移动(同共享秒完成)
            </button>
            <button
              onClick={() => setMode('copy')}
              className={`btn btn-sm flex-1 whitespace-nowrap ${mode === 'copy' ? 'btn-primary' : ''}`}
            >
              复制(保留源)
            </button>
          </div>

          {/* 目标共享 */}
          <label className="mb-1 block text-sm font-medium">目标共享</label>
          <select
            value={dstShareId}
            onChange={(e) => { setDstShareId(e.target.value); setDstDir(''); setDstDirInput(''); setBrowsePath('') }}
            className="select select-bordered select-sm mb-3 w-full"
          >
            {shares.length === 0 && <option value="">(无可写共享)</option>}
            {shares.map((s) => (
              <option key={s.share_id} value={s.share_id}>
                {s.name}({s.share_id}){s.share_id === srcShareId ? ' — 当前' : ''}
              </option>
            ))}
          </select>

          {/* 目标目录 */}
          <label className="mb-1 block text-sm font-medium">目标目录</label>
          <div className="mb-2 flex gap-2">
            <input
              value={dstDirInput}
              onChange={(e) => { setDstDirInput(e.target.value); setDstDir(e.target.value.replace(/^\/+|\/+$/g, '')) }}
              placeholder="留空 = 目标共享根目录; 或输入相对路径"
              className="input input-bordered input-sm min-w-0 flex-1"
            />
            <button
              onClick={openBrowser}
              disabled={!dstShareId}
              className="btn btn-sm shrink-0 whitespace-nowrap"
            >
              浏览…
            </button>
          </div>

          {/* 目录选择器 */}
          {browsing && (
            <div className="mb-3 rounded border border-base-200 bg-base-200/50 p-2">
              <div className="mb-2 flex flex-wrap items-center gap-2 text-xs">
                <button
                  onClick={() => { setBrowsePath(''); loadBrowse(dstShareId, '') }}
                  className="whitespace-nowrap text-primary hover:underline"
                >
                  🏠 {shareName(dstShareId)} 根
                </button>
                {browsePath.split('/').filter(Boolean).map((c, i, arr) => (
                  <span key={i} className="flex items-center gap-1">
                    <span className="opacity-40">/</span>
                    <button
                      onClick={() => { const np = arr.slice(0, i + 1).join('/'); setBrowsePath(np); loadBrowse(dstShareId, np) }}
                      className="break-all text-primary hover:underline"
                    >
                      {c}
                    </button>
                  </span>
                ))}
                {browsePath && (
                  <button
                    onClick={() => {
                      const parts = browsePath.split('/').filter(Boolean)
                      parts.pop()
                      const np = parts.join('/')
                      setBrowsePath(np)
                      loadBrowse(dstShareId, np)
                    }}
                    className="ml-auto whitespace-nowrap opacity-60 hover:underline"
                  >
                    ← 上级
                  </button>
                )}
              </div>
              {browseLoading && <div className="py-2 text-xs opacity-60">加载中…</div>}
              {browseError && <div className="py-2 text-xs text-error break-all">{browseError}</div>}
              {!browseLoading && !browseError && browseEntries.length === 0 && (
                <div className="py-2 text-xs opacity-60">(无子目录)</div>
              )}
              <div className="max-h-40 space-y-1 overflow-y-auto">
                {browseEntries.map((e) => (
                  <button
                    key={e.name}
                    onClick={() => enterDir(e.name)}
                    className="flex w-full items-center gap-2 rounded px-2 py-1 text-left text-sm hover:bg-base-200"
                  >
                    <Icon name="folder" className="h-4 w-4 shrink-0 text-primary" />
                    <span className="break-all">{e.name}</span>
                  </button>
                ))}
              </div>
              <div className="mt-2 flex justify-end gap-2">
                <button onClick={() => setBrowsing(false)} className="btn btn-xs whitespace-nowrap">
                  关闭
                </button>
                <button
                  onClick={pickCurrent}
                  className="btn btn-primary btn-xs whitespace-nowrap"
                >
                  选择当前目录{browsePath ? ` (${browsePath})` : ' (根)'}
                </button>
              </div>
            </div>
          )}

          {selfNest && (
            <div className="alert alert-warning mb-2 text-xs">
              <span className="break-all">⚠️ 目标目录不能是源目录本身或其子目录(会造成无限递归)。</span>
            </div>
          )}
          {mode === 'move' && dstShareId !== srcShareId && isDir && (
            <div className="alert alert-warning mb-2 text-xs">
              <span className="break-all">⚠️ 跨共享移动目录 = 先完整复制到目标、校验后再删源; 删除失败会保留源并报错。</span>
            </div>
          )}
          {formError && (
            <div className="alert alert-error mb-2 text-sm"><span className="break-all">{formError}</span></div>
          )}

          <div className="flex justify-end gap-2">
            <button onClick={onClose} className="btn btn-sm whitespace-nowrap">
              取消
            </button>
            <button
              onClick={submit}
              disabled={submitting || !dstShareId || selfNest || shares.length === 0}
              className="btn btn-primary btn-sm whitespace-nowrap"
            >
              {submitting ? '提交中…' : mode === 'move' ? '移动' : '复制'}
            </button>
          </div>
        </>
      ) : (
        /* ---- 异步任务进度 ---- */
        <>
          {task && (
            <>
              <div className="mb-2 break-all text-sm opacity-60">
                {task.src_share_id}:{task.src_path} → {task.dst_share_id}:{task.dst_path ? task.dst_path + '/' : ''}{task.name}
              </div>
              <div className="mb-1 flex items-center justify-between text-xs opacity-60">
                <span>
                  {task.bytes_total > 0
                    ? `${(task.bytes_done / 1048576).toFixed(1)} / ${(task.bytes_total / 1048576).toFixed(1)} MB`
                    : `${task.entries_done} / ${task.entries_total} 个文件`}
                </span>
                <span>{pct}%</span>
              </div>
              <progress
                className={`progress progress-sm w-full ${task.state === 'failed' ? 'progress-error' : task.state === 'completed' ? 'progress-success' : 'progress-primary'}`}
                value={task.state === 'completed' ? 100 : pct}
                max={100}
              />
              {task.state === 'failed' && task.error && (
                <div className="alert alert-error mt-3 text-sm"><span className="break-all">{task.error}</span></div>
              )}
              {task.state === 'failed' && (
                <div className="mt-3 text-xs opacity-60">
                  失败时目标侧临时产物已自动清理, 源文件保持完整。
                </div>
              )}
            </>
          )}
          <div className="mt-4 flex justify-end gap-2">
            {task?.state === 'running' && (
              <button
                onClick={() => { stopPolling(); setPhase('form'); setTask(null) }}
                className="btn btn-sm whitespace-nowrap"
              >
                后台继续(关闭弹窗)
              </button>
            )}
            {task && task.state !== 'running' && (
              <button onClick={onClose} className="btn btn-primary btn-sm whitespace-nowrap">
                关闭
              </button>
            )}
          </div>
        </>
      )}
    </Modal>
  )
}

// mapTransferError — 传输接口错误文案(与 Files.tsx errorText 风格一致)。
function mapTransferError(status: number | null, msg: string): string {
  if (status === 409) return `目标已存在同名文件/目录 (409): ${msg || '冲突'} — 不会静默覆盖`
  if (status === 403) return `没有权限执行此操作 (403): ${msg || 'access denied'}`
  if (status === 404) return `源文件或目录不存在 (404)`
  if (status === 400) {
    if (msg.includes('itself')) return '不能把目录移动/复制到它自己内部 (400)'
    if (msg.includes('parent')) return '目标父目录不存在 (400) — 请先在目标共享里建好目录'
    if (msg.includes('limit')) return '超出传输限制(深度/文件数/总大小) (400)'
    return `请求参数错误 (400): ${msg || 'bad request'}`
  }
  return msg || '操作失败'
}
