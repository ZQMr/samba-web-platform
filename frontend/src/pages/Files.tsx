import { useEffect, useState, useCallback, useRef } from 'react'
import { useParams, useNavigate, useSearchParams } from 'react-router-dom'
import { api, FileEntry, DiskUsage } from '../lib/api'
import AppHeader from '../components/AppHeader'
import { ChunkUploader } from '../lib/upload'
import CapacityBar from '../components/CapacityBar'
import { formatBytes } from '../lib/format'
import Modal from '../components/Modal'
import Icon from '../components/icons'
import type { IconName } from '../components/icons'
import PreviewModal, { PreviewTarget } from '../components/PreviewModal'
import MoveCopyModal from '../components/MoveCopyModal'
import { mediaKind, canPreview, buildM3U, downloadM3U, toAbsoluteUrl } from '../lib/media'

type SortKey = 'name' | 'size' | 'mod_time'
type SortDir = 'asc' | 'desc'

// 文件类型图标(2026-12-16 换肤): 目录/视频/音频/图片/文本/其他。
// 复用 media.ts 的后缀分类, 文本/图片/音视频各自图标, 其余归"其他"。
// 2026-12-21 起导出: 搜索页结果列表共用同一套图标映射(单一来源防漂移;
// 参数是结构兼容的 FileEntry 形状, SearchHit 含同名字段可直接传入)。
export function fileIcon(entry: FileEntry): IconName {
  if (entry.is_dir) return 'folder'
  const kind = mediaKind(entry.name)
  switch (kind) {
    case 'video': return 'video'
    case 'audio': return 'audio'
    case 'image': return 'image'
    case 'text': return 'text'
    default: return 'file'
  }
}

// 图标着色(与操作语义一致): 目录主色, 视频紫, 音频青, 图片绿, 文本灰。
// 2026-12-21 起导出: 搜索页共用(见 fileIcon 注释)。
export function fileIconCls(entry: FileEntry): string {
  if (entry.is_dir) return 'text-primary'
  const kind = mediaKind(entry.name)
  switch (kind) {
    case 'video': return 'text-purple-500'
    case 'audio': return 'text-cyan-500'
    case 'image': return 'text-success'
    case 'text': return 'opacity-60'
    default: return 'opacity-60'
  }
}

// 错误文案映射: 403/409/500 分别显示不同提示。
// 修复(2026-12-09 问题二): 403/500 不再吞掉后端真实文本 — 真实共享
// can_write=0 时后端返回 "access denied to this share", 之前被替换成
// 笼统文案, 用户看不到"为什么不能写"。现在保留服务端原文并前置状态码。
// 2026-12-21 起导出: 搜索页错误展示共用同一映射(400/403/404/500 原文)。
export function errorText(status: number | null, msg: string): string {
  if (status === 403) {
    if (msg.includes('traversal')) return '路径不合法(疑似路径穿越, 已拦截)'
    // 目录级 ACL(2026-12-11): 目标路径不在角色授权子树内。
    if (msg.includes('outside allowed directory')) return '该目录不在你的授权范围内(目录级权限限制)'
    // 2026-12-09: 底层 CIFS/SMB 权限拒绝(EACCES/EPERM)后端映射 403,
    // 展示"没有写入/删除权限"而不是干巴巴的 500/无权限。
    // 2026-12-09 追加: 浏览/下载的只读拒绝(no read permission)单独文案。
    if (msg.includes('read')) return `没有访问权限 (403): ${msg}`
    if (msg.includes('permission denied')) return `没有写入/删除权限 (403): ${msg}`
    return `无权限执行此操作 (403): ${msg || 'access denied'}`
  }
  if (status === 409) return msg.includes('empty') ? '目录非空 — 如需递归删除请在弹窗勾选"递归删除"' : `目标已存在或未就绪 (409): ${msg || '冲突'}`
  if (status === 404) return '文件或目录不存在(可能已被他人删除)'
  if (status === 400) return msg.includes('confirm') ? '缺少二次确认参数' : msg.includes('parent') ? '父目录不存在' : `请求参数错误 (400): ${msg || 'bad request'}`
  if (status === 500) return `服务器内部错误 (500): ${msg || 'internal error'}`
  return msg || '操作失败'
}

// parseModTime: 把 mod_time 解析成有效时间戳(毫秒); null/空/非法/年份<=1970 返回 null。
// 后端 ListDir 对目录/符号链接返回 mod_time=null(零时间已被后端指针语义挡掉),
// 本函数是前端最后一道防线: 即便旧后端/其他源发来 0001-01-01..., 年份<=1970
// 也判为缺失。formatDate 显示与 mod_time 排序共用, 保证不产生 NaN、排序稳定。
function parseModTime(iso: string | null): number | null {
  if (!iso) return null
  const t = new Date(iso).getTime()
  if (Number.isNaN(t)) return null
  if (new Date(t).getUTCFullYear() <= 1970) return null
  return t
}

interface ConfirmState {
  kind: 'delete-file' | 'delete-dir'
  path: string
}

export default function FilesPage() {
  const { shareId } = useParams<{ shareId: string }>()
  const navigate = useNavigate()
  const [searchParams] = useSearchParams()

  // 搜索跳转落地(2026-12-21 文件名搜索): 支持 ?path=<共享内相对路径> 指定
  // 初始目录(搜索页点目录命中项跳这里)。只接受干净相对路径 — 前导斜杠或
  // ".." 组件一律回落根目录(与 files API 的 path 契约同款, 后端本会 403,
  // 前端先滤一层体验更好)。站内目录点击不回写 URL, 刷新后回落到 URL 里
  // 最近一次的 path 参数(已知限制, 见交付说明)。
  const qpSafe = (raw: string | null): string => {
    const p = raw ?? ''
    return p.startsWith('/') || p.split('/').includes('..') ? '' : p
  }
  const [path, setPath] = useState(() => qpSafe(searchParams.get('path')))
  // 从搜索页跳到同一共享但不同 path 时(组件不重挂载), URL 参数变化同步进
  // 目录状态; 站内导航不改 URL, 此 effect 不会被触发。
  useEffect(() => {
    setPath(qpSafe(searchParams.get('path')))
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [searchParams])

  const [entries, setEntries] = useState<FileEntry[]>([])
  const [diskUsage, setDiskUsage] = useState<DiskUsage | undefined>(undefined)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [sortKey, setSortKey] = useState<SortKey>('name')
  const [sortDir, setSortDir] = useState<SortDir>('asc')

  // 写操作 UI 状态
  const [csrfToken, setCsrfToken] = useState('')
  const [showMkdir, setShowMkdir] = useState(false)
  const [mkdirName, setMkdirName] = useState('')
  const [renamingPath, setRenamingPath] = useState<string | null>(null)
  const [renameValue, setRenameValue] = useState('')
  const [confirmState, setConfirmState] = useState<ConfirmState | null>(null)
  const [confirmRecursive, setConfirmRecursive] = useState(false)
  const [actionError, setActionError] = useState('')
  const [busy, setBusy] = useState(false)

  // ---- 移动/复制弹窗(2026-12-16) ----
  // transferTarget 非空时渲染 MoveCopyModal; 存源条目信息(共享内相对路径)。
  const [transferTarget, setTransferTarget] = useState<{ name: string; path: string; isDir: boolean } | null>(null)

  // ---- 多媒体预览/本地播放状态(2026-12-11 新增) ----
  const [preview, setPreview] = useState<PreviewTarget | null>(null)
  const [localPlayErr, setLocalPlayErr] = useState('')

  // ---- 轻量 Toast(2026-12-16 换肤): 只增强成功/失败反馈, 不替代现有
  // 错误横幅(actionError/error)。6s 自动消失, 手动可点 ✕ 关闭。
  const [toast, setToast] = useState<{ kind: 'success' | 'error'; text: string } | null>(null)
  const toastTimer = useRef<number | null>(null)
  const showToast = useCallback((kind: 'success' | 'error', text: string) => {
    if (toastTimer.current) window.clearTimeout(toastTimer.current)
    setToast({ kind, text })
    toastTimer.current = window.setTimeout(() => setToast(null), 6000)
  }, [])
  useEffect(() => () => { if (toastTimer.current) window.clearTimeout(toastTimer.current) }, [])

  // ---- 上传状态(阶段3) ----
  const [uploading, setUploading] = useState<{
    name: string
    sent: number
    total: number
    state: 'uploading' | 'paused' | 'merging' | 'done' | 'error'
    error?: string
  } | null>(null)
  const uploaderRef = useRef<ChunkUploader | null>(null)
  const fileInputRef = useRef<HTMLInputElement>(null)
  // 覆盖确认(2026-12-21 显式覆盖): 当前目录选中与已有文件同名的待传文件;
  // 弹窗确认后 startUpload(file, true); null 时不显示弹窗。
  const [overwritePending, setOverwritePending] = useState<File | null>(null)

  const startUpload = (file: File, overwrite: boolean) => {
    if (!csrfToken) return
    // 上传前空间校验: 剩余空间不足直接拦截, 不发请求
    if (diskUsage && file.size > diskUsage.free_bytes) {
      setActionError(
        `剩余空间不足: 需要 ${formatBytes(file.size)}, 仅剩 ${formatBytes(diskUsage.free_bytes)}`
      )
      return
    }
    const targetPath = path ? `${path}/${file.name}` : file.name
    const up = new ChunkUploader(file, shareId!, targetPath, csrfToken, (sent, total, state, err) => {
      if (state === 'pending') return // 初始态不上报
      // 修复(2026-12-09): 接收 upload.ts 回传的 error 文本, 存进 uploading.error,
      // 否则下面的红框(uploading.error && ...)永远是空, 用户只看到"0/1 片 (0%)"。
      setUploading({ name: file.name, sent, total, state, error: err })
      if (state === 'done') {
        setTimeout(() => {
          setUploading(null)
          uploaderRef.current = null
          refresh()
        }, 800)
      }
      // merging 黄态(2026-12-13): 分片已传完, 服务器后台合并中。
      // 不报红、不清除进度条; 每 30s 探测一次 status, completed → 刷新列表,
      // merge_failed → 转红报错。用户也可手动刷新页面查看。
      if (state === 'merging' && uploaderRef.current) {
        const upId = uploaderRef.current.getState().uploadId
        const probe = async () => {
          try {
            // 与 upload.ts 同源的裸 fetch(带 cookie); api.ts 的 request 是私有函数未导出
            const res = await fetch(`/api/uploads/${upId}/status`, { credentials: 'include' })
            if (!res.ok) throw new Error(`HTTP ${res.status}`)
            const st = (await res.json()) as { state: string }
            if (st.state === 'completed') {
              setUploading(null)
              uploaderRef.current = null
              refresh()
            } else if (st.state === 'merge_failed') {
              setUploading((u) => u && { ...u, state: 'error', error: 'merge failed on server (see server log)' })
            } else {
              setTimeout(probe, 30000)
            }
          } catch {
            setTimeout(probe, 30000) // 探测失败(网络抖动等)继续等, 不报红
          }
        }
        setTimeout(probe, 30000)
      }
    }, overwrite)
    uploaderRef.current = up
    up.start()
  }

  const handleUploadFile = (file: File) => {
    if (!csrfToken) return
    // 覆盖预检(2026-12-21 显式覆盖, 老大拍板): 当前目录列表存在同名文件 →
    // 弹确认框不发起上传, 确认后才带 overwrite=1 走 startUpload。列表滞后
    // 窗口(列目录后他人新建同名)由合并守卫兜底 — 无标志同名拒绝照旧,
    // 绝不意外覆盖。
    const existing = entries.find((e) => e.name === file.name && !e.is_dir)
    if (existing) {
      setOverwritePending(file)
      return
    }
    startUpload(file, false)
  }

  const pauseUpload = () => uploaderRef.current?.pause()
  const resumeUpload = () => uploaderRef.current?.resume()

  const refresh = useCallback(() => {
    setLoading(true)
    setError('')
    api
      .files(shareId!, path)
      .then((r) => { setEntries(r.entries); setDiskUsage(r.disk_usage) })
      .catch((e) => {
        // 修复(2026-12-09 幽灵目录500): 带状态码走 errorText 映射,
        // 403/404 显示友好文案而不是裸的 "internal error"。
        const err = e as { message?: string; status?: number }
        setError(errorText(err.status ?? null, err.message || ''))
      })
      .finally(() => setLoading(false))
  }, [shareId, path])

  // RBAC(2026-12-11): 当前共享的 can_write — 决定"新建目录/上传/重命名/删除"
  // 按钮是否渲染。从 /api/shares 列表里找当前 shareId 的授权。
  // fail-closed: 拿不到列表或找不到该共享 → canWrite=false(隐藏写按钮)。
  const [canWrite, setCanWrite] = useState(false)
  useEffect(() => {
    if (!shareId) return
    api.shares()
      .then((r) => {
        const sv = r.shares.find((s) => s.share_id === shareId)
        setCanWrite(!!sv && sv.can_write && sv.online)
      })
      .catch(() => setCanWrite(false))
  }, [shareId])

  useEffect(() => {
    refresh()
  }, [refresh])

  useEffect(() => {
    api.csrf().then((r) => setCsrfToken(r.token)).catch(() => {})
  }, [])

  // 容量条每 5s 自动刷新(2026-12-13): 只更新 diskUsage state — 不重拉目录列表、
  // 不打断视频播放/表单输入; 静默容错(失败无弹窗), 卸载时 clearInterval。
  useEffect(() => {
    if (!shareId) return
    const timer = setInterval(() => {
      api.sharesUsage()
        .then((r) => {
          const u = r.usages.find((x) => x.share_id === shareId)
          // 离线盘 usage=null: 保留旧值, 避免容量条闪没
          if (u && u.disk_usage) setDiskUsage(u.disk_usage)
        })
        .catch(() => {}) // 静默: 轮询失败不打扰用户
    }, 5000)
    return () => clearInterval(timer)
  }, [shareId])

  const sortedEntries = [...entries].sort((a, b) => {
    // 目录优先
    if (a.is_dir !== b.is_dir) return a.is_dir ? -1 : 1
    let cmp = 0
    switch (sortKey) {
      case 'name':
        cmp = a.name.localeCompare(b.name)
        break
      case 'size':
        cmp = a.size - b.size
        break
      case 'mod_time': {
        const ta = parseModTime(a.mod_time)
        const tb = parseModTime(b.mod_time)
        if (ta === null && tb === null) {
          // 两侧都缺失(目录 vs 目录): 按名称回退, 保证稳定排序、不产生 NaN
          cmp = a.name.localeCompare(b.name)
        } else if (ta === null) {
          cmp = 1 // 单侧缺失: 缺失方排后(升序), 降序由末尾统一翻转
        } else if (tb === null) {
          cmp = -1
        } else {
          cmp = ta - tb
        }
        break
      }
    }
    return sortDir === 'asc' ? cmp : -cmp
  })

  const toggleSort = (key: SortKey) => {
    if (sortKey === key) {
      setSortDir(sortDir === 'asc' ? 'desc' : 'asc')
    } else {
      setSortKey(key)
      setSortDir('asc')
    }
  }

  const breadcrumbs = path ? path.split('/').filter(Boolean) : []
  const joinPath = (p: string) => (path ? `${path}/${p}` : p)

  const handleDownload = (entryPath: string) => {
    // 直接用浏览器下载(X-Accel-Redirect 由 Nginx 处理)
    window.open(`/api/shares/${shareId}/download?path=${encodeURIComponent(entryPath)}`, '_blank')
  }

  // ---- 多媒体预览/本地播放(2026-12-11 新增) ----

  /** 网页内预览: 图片/文本/视频/音频都弹 Modal, src 走带 Cookie 的下载接口。 */
  const handlePreview = (entry: FileEntry, entryPath: string) => {
    const kind = mediaKind(entry.name)
    if (!kind || !canPreview(kind, entry.size)) return
    setPreview({ shareId: shareId!, path: entryPath, name: entry.name, size: entry.size, kind })
  }

  /**
   * 本地播放(核心): 浏览器沙箱无法直接唤起 PotPlayer/VLC, 且本地播放器
   * 发请求带不上浏览器 Cookie。破局: 先调 stream-token 拿带 HMAC 签名的
   * 临时直链(2h 时效, 绑定 share+path), 再生成标准 M3U 文本让浏览器下载,
   * 用户双击 .m3u8 即由本地播放器拉流播放。
   */
  const handleLocalPlay = async (entry: FileEntry, entryPath: string) => {
    setLocalPlayErr('')
    try {
      const r = await api.streamToken(shareId!, entryPath)
      const absUrl = toAbsoluteUrl(r.url)
      const m3u = buildM3U(absUrl, entry.name)
      downloadM3U(m3u, entry.name)
    } catch (e: unknown) {
      const err = e as { message?: string; status?: number }
      setLocalPlayErr(errorText(err.status ?? null, err.message || ''))
      setTimeout(() => setLocalPlayErr(''), 6000)
    }
  }

  // ---- 写操作 ----
  const runAction = async (fn: () => Promise<void>, okMsg?: string) => {
    setBusy(true)
    setActionError('')
    try {
      await fn()
      if (okMsg) showToast('success', okMsg)
      refresh()
    } catch (e: unknown) {
      const err = e as { message?: string; status?: number }
      const msg = errorText(err.status ?? null, err.message || '')
      setActionError(msg)
      showToast('error', msg)
    } finally {
      setBusy(false)
    }
  }

  const doMkdir = () =>
    runAction(async () => {
      await api.mkdir(shareId!, joinPath(mkdirName.trim()), csrfToken)
      setShowMkdir(false)
      setMkdirName('')
    }, `目录「${mkdirName.trim()}」已创建`)

  const doRename = (oldPath: string) =>
    runAction(async () => {
      await api.rename(shareId!, oldPath, joinPath(renameValue.trim()), csrfToken)
      setRenamingPath(null)
      setRenameValue('')
    }, '重命名成功')

  const doDelete = () =>
    runAction(async () => {
      const cs = confirmState!
      await api.deleteFile(shareId!, cs.path, csrfToken, confirmRecursive)
      setConfirmState(null)
      setConfirmRecursive(false)
    }, '已移入回收站(保留 30 天)')

  const formatDate = (iso: string | null): string => {
    const t = parseModTime(iso)
    // null/空/非法/年份<=1970 → 全角破折号占位, 绝不显示 1/01/01 08:05
    if (t === null) return '—'
    const d = new Date(t)
    return d.toLocaleString('zh-CN', { year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit' })
  }

  if (error && error.includes('access denied')) {
    return (
      <div className="flex min-h-screen items-center justify-center bg-base-100">
        <div className="text-center">
          <div className="mb-4 text-lg text-error">无权限访问此共享</div>
          <button onClick={() => navigate('/shares')} className="btn btn-ghost btn-sm text-primary hover:underline">
            ← 返回共享列表
          </button>
        </div>
      </div>
    )
  }

  return (
    <div className="min-h-screen bg-base-100">
      <AppHeader
        title="文件浏览"
        searchShareId={shareId}
        back={
          <button onClick={() => navigate('/shares')} className="btn btn-ghost btn-sm shrink-0 whitespace-nowrap text-primary hover:underline">
            ← 共享列表
          </button>
        }
      />

      <main className="mx-auto max-w-5xl p-4 md:p-6">
        {/* 容量条 */}
        {diskUsage && (
          <div className="card mb-4 border border-base-200 bg-base-100 p-4 shadow-sm">
            <CapacityBar usage={diskUsage} />
          </div>
        )}
        {/* 面包屑(移动端可换行) */}
        <nav className="mb-4 flex flex-wrap items-center text-sm">
          <button onClick={() => setPath('')} className="whitespace-nowrap text-primary hover:underline">
            根目录
          </button>
          {breadcrumbs.map((crumb, i) => (
            <span key={i} className="flex items-center">
              <span className="mx-2 opacity-40">/</span>
              <button
                onClick={() => setPath(breadcrumbs.slice(0, i + 1).join('/'))}
                className="break-all text-left text-primary hover:underline"
              >
                {crumb}
              </button>
            </span>
          ))}
        </nav>

        {/* 操作栏(RBAC: 无 can_write 权限时整个写操作栏隐藏 — 后端仍有 403 强制) */}
        {canWrite && (
        <div className="mb-4 flex flex-wrap items-center gap-2">
          <button
            onClick={() => { setShowMkdir(true); setActionError('') }}
            className="btn btn-primary btn-sm shrink-0 gap-1 whitespace-nowrap"
          >
            + 新建目录
          </button>
          <button
            onClick={() => fileInputRef.current?.click()}
            disabled={!!uploading && uploading.state === 'uploading'}
            className="btn btn-primary btn-sm shrink-0 gap-1 whitespace-nowrap"
          >
            <Icon name="download" className="h-3.5 w-3.5 rotate-180" />
            上传文件
          </button>
          <input
            ref={fileInputRef}
            type="file"
            className="hidden"
            onChange={(e) => {
              const f = e.target.files?.[0]
              if (f) handleUploadFile(f)
              e.target.value = ''
            }}
          />
          {actionError && !confirmState && (
            <span className="rounded bg-error/10 px-3 py-1.5 text-sm text-error break-all">{actionError}</span>
          )}
          {localPlayErr && (
            <span className="rounded bg-error/10 px-3 py-1.5 text-sm text-error break-all">{localPlayErr}</span>
          )}
        </div>
        )}

        {/* 上传进度条(阶段3) */}
        {uploading && (
          <div className="card mb-4 border border-base-200 bg-base-100 p-3 shadow-sm">
            <div className="mb-1 flex items-center justify-between text-sm">
              <span className="break-all font-medium">
                {uploading.state === 'uploading' && '⬆ 上传中'}
                {uploading.state === 'paused' && '⏸ 已暂停'}
                {uploading.state === 'merging' && '🟡 服务器后台合并中'}
                {uploading.state === 'done' && '✅ 上传完成'}
                {uploading.state === 'error' && '❌ 上传失败'}
                ：{uploading.name}
              </span>
              <span className="whitespace-nowrap opacity-60">
                {uploading.sent}/{uploading.total} 片
                {uploading.total > 0 && ` (${Math.round((uploading.sent / uploading.total) * 100)}%)`}
              </span>
            </div>
            <progress
              className={`progress progress-sm w-full ${
                uploading.state === 'error' ? 'progress-error'
                  : uploading.state === 'done' ? 'progress-success'
                  : uploading.state === 'merging' ? 'progress-warning'
                  : 'progress-primary'
              }`}
              value={uploading.total ? (uploading.sent / uploading.total) * 100 : 0}
              max={100}
            />
            {uploading.state === 'merging' && (
              <div className="mt-1 text-xs text-warning">
                大文件正在服务器后台合并，请稍后刷新页面查看，请勿重复上传。
              </div>
            )}
            {uploading.error && <div className="mt-1 break-all text-xs text-error">{uploading.error}</div>}
            <div className="mt-2 flex gap-2">
              {uploading.state === 'uploading' && (
                <button onClick={pauseUpload} className="btn btn-xs whitespace-nowrap">
                  ⏸ 暂停
                </button>
              )}
              {(uploading.state === 'paused' || uploading.state === 'error') && (
                <button onClick={resumeUpload} className="btn btn-xs whitespace-nowrap">
                  ▶ 恢复(断点续传)
                </button>
              )}
            </div>
          </div>
        )}

        {/* 新建目录输入框(RBAC: canWrite 才允许打开) */}
        {showMkdir && canWrite && (
          <div className="card mb-4 flex flex-wrap items-center gap-2 border border-base-200 bg-base-100 p-3 shadow-sm">
            <input
              autoFocus
              value={mkdirName}
              onChange={(e) => setMkdirName(e.target.value)}
              onKeyDown={(e) => e.key === 'Enter' && mkdirName.trim() && doMkdir()}
              placeholder="目录名称"
              className="input input-bordered input-sm min-w-0 flex-1"
            />
            <button
              onClick={doMkdir}
              disabled={busy || !mkdirName.trim()}
              className="btn btn-primary btn-sm whitespace-nowrap"
            >
              创建
            </button>
            <button onClick={() => setShowMkdir(false)} className="btn btn-sm whitespace-nowrap">
              取消
            </button>
          </div>
        )}

        {loading && (
          <div className="flex items-center gap-2 opacity-60">
            <span className="loading loading-spinner loading-sm"></span>
            加载中…
          </div>
        )}
        {error && !error.includes('access denied') && (
          <div className="alert alert-error mb-4 text-sm">
            <span className="break-all">{error}</span>
            {path && (
              <button
                onClick={() => {
                  const parts = path.split('/').filter(Boolean)
                  parts.pop()
                  setPath(parts.join('/'))
                }}
                className="btn btn-ghost btn-xs shrink-0"
              >
                ← 返回上级
              </button>
            )}
          </div>
        )}

        {!loading && !error && (
          <div className="overflow-x-auto rounded-lg border border-base-200 bg-base-100 shadow-sm">
            <table className="table w-full min-w-[560px]">
              <thead>
                <tr>
                  <th
                    className="cursor-pointer whitespace-nowrap text-sm hover:bg-base-200"
                    onClick={() => toggleSort('name')}
                  >
                    名称 {sortKey === 'name' && (sortDir === 'asc' ? '↑' : '↓')}
                  </th>
                  <th
                    className="cursor-pointer whitespace-nowrap text-right text-sm hover:bg-base-200"
                    onClick={() => toggleSort('size')}
                  >
                    大小 {sortKey === 'size' && (sortDir === 'asc' ? '↑' : '↓')}
                  </th>
                  <th
                    className="cursor-pointer whitespace-nowrap text-right text-sm hover:bg-base-200"
                    onClick={() => toggleSort('mod_time')}
                  >
                    修改时间 {sortKey === 'mod_time' && (sortDir === 'asc' ? '↑' : '↓')}
                  </th>
                  <th className="whitespace-nowrap text-right text-sm">操作</th>
                </tr>
              </thead>
              <tbody>
                {path && (
                  <tr className="hover:bg-base-200">
                    <td colSpan={4} className="px-4 py-3">
                      <button
                        onClick={() => {
                          const parts = path.split('/').filter(Boolean)
                          parts.pop()
                          setPath(parts.join('/'))
                        }}
                        className="btn btn-ghost btn-xs text-primary hover:underline"
                      >
                        ← 返回上级
                      </button>
                    </td>
                  </tr>
                )}
                {sortedEntries.length === 0 && (
                  <tr>
                    <td colSpan={4} className="px-4 py-8 text-center opacity-60">
                      <Icon name="folder" className="mx-auto mb-2 h-8 w-8" />
                      空目录
                    </td>
                  </tr>
                )}
                {sortedEntries.map((entry) => {
                  const entryPath = joinPath(entry.name)
                  return (
                    <tr key={entry.name} className="hover:bg-base-200">
                      <td className="py-2">
                        {renamingPath === entryPath ? (
                          <div className="flex flex-wrap items-center gap-2">
                            <input
                              autoFocus
                              value={renameValue}
                              onChange={(e) => setRenameValue(e.target.value)}
                              onKeyDown={(e) => {
                                if (e.key === 'Enter' && renameValue.trim()) doRename(entryPath)
                                if (e.key === 'Escape') setRenamingPath(null)
                              }}
                              className="input input-bordered input-sm min-w-0 flex-1"
                            />
                            <button
                              onClick={() => doRename(entryPath)}
                              disabled={busy || !renameValue.trim()}
                              className="btn btn-primary btn-xs whitespace-nowrap"
                            >
                              确定
                            </button>
                            <button
                              onClick={() => setRenamingPath(null)}
                              className="btn btn-xs whitespace-nowrap"
                            >
                              取消
                            </button>
                          </div>
                        ) : entry.is_dir ? (
                          <button
                            onClick={() => setPath(entryPath)}
                            className="flex items-center gap-2 break-all text-left text-primary hover:underline"
                          >
                            <Icon name="folder" className={`h-4 w-4 shrink-0 ${fileIconCls(entry)}`} />
                            <span>{entry.name}</span>
                          </button>
                        ) : (
                          <div className="flex items-center gap-2 break-all">
                            <Icon name={fileIcon(entry)} className={`h-4 w-4 shrink-0 ${fileIconCls(entry)}`} />
                            <span>{entry.name}</span>
                          </div>
                        )}
                      </td>
                      <td className="whitespace-nowrap py-2 text-right text-sm opacity-60">
                        {entry.is_dir ? '-' : formatBytes(entry.size)}
                      </td>
                      <td className="whitespace-nowrap py-2 text-right text-sm opacity-60">
                        {formatDate(entry.mod_time)}
                      </td>
                      <td className="py-2 text-right">
                        <div className="flex flex-nowrap items-center justify-end gap-1">
                          {!entry.is_dir && (() => {
                            const kind = mediaKind(entry.name)
                            return (
                              <>
                                {/* 网页播放/预览: 图片/文本/视频/音频按后缀渲染 */}
                                {kind && canPreview(kind, entry.size) && (
                                  <button
                                    onClick={() => handlePreview(entry, entryPath)}
                                    className="btn btn-xs gap-1 whitespace-nowrap border-purple-400 bg-transparent text-purple-500 hover:bg-purple-500/10"
                                    title={kind === 'text' ? '文本预览' : kind === 'image' ? '图片预览' : '网页内播放'}
                                  >
                                    <Icon name="play" className="h-3 w-3" />
                                    {kind === 'video' || kind === 'audio' ? '网页播放' : '预览'}
                                  </button>
                                )}
                                {/* 本地播放: 视频/音频才给(生成 M3U 直链) */}
                                {(kind === 'video' || kind === 'audio') && (
                                  <button
                                    onClick={() => handleLocalPlay(entry, entryPath)}
                                    className="btn btn-xs gap-1 whitespace-nowrap border-success bg-transparent text-success hover:bg-success/10"
                                    title="生成 M3U 直链, 交给本地播放器(PotPlayer/VLC)播放"
                                  >
                                    <Icon name="download" className="h-3 w-3" />
                                    本地播放
                                  </button>
                                )}
                              </>
                            )
                          })()}
                          {!entry.is_dir && (
                            <button
                              onClick={() => handleDownload(entryPath)}
                              className="btn btn-xs gap-1 whitespace-nowrap"
                            >
                              <Icon name="download" className="h-3 w-3" />
                              下载
                            </button>
                          )}
                          {/* RBAC: 重命名/删除仅 can_write 时渲染(后端仍有 403 强制) */}
                          {canWrite && (
                            <button
                              onClick={() => { setRenamingPath(entryPath); setRenameValue(entry.name) }}
                              className="btn btn-xs whitespace-nowrap"
                            >
                              重命名
                            </button>
                          )}
                          {canWrite && (
                            <button
                              onClick={() => {
                                setConfirmState({
                                  kind: entry.is_dir ? 'delete-dir' : 'delete-file',
                                  path: entryPath,
                                })
                                setConfirmRecursive(false)
                                setActionError('')
                              }}
                              className="btn btn-xs whitespace-nowrap border-error bg-transparent text-error hover:bg-error/10"
                            >
                              删除
                            </button>
                          )}
                          {/* 移动/复制(2026-12-16): 文件与目录都可; 弹窗内选模式+目标 */}
                          {canWrite && (
                            <button
                              onClick={() => {
                                setTransferTarget({ name: entry.name, path: entryPath, isDir: entry.is_dir })
                                setActionError('')
                              }}
                              className="btn btn-xs whitespace-nowrap"
                              title="移动或复制到其他目录/共享"
                            >
                              移动/复制
                            </button>
                          )}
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

      {/* 多媒体预览弹窗(2026-12-11 新增) */}
      {preview && (
        <PreviewModal target={preview} onClose={() => setPreview(null)} />
      )}

      {/* 移动/复制弹窗(2026-12-16 新增) */}
      {transferTarget && shareId && (
        <MoveCopyModal
          srcShareId={shareId}
          srcName={transferTarget.name}
          srcPath={transferTarget.path}
          isDir={transferTarget.isDir}
          csrfToken={csrfToken}
          onClose={() => setTransferTarget(null)}
          onDone={() => refresh()}
        />
      )}

      {/* 覆盖上传确认弹窗(2026-12-21 显式覆盖): 同名已存在→确认才覆盖;
          三退路(✕/遮罩/ESC)+取消按钮, 与删除确认弹窗同款 */}
      {overwritePending && (() => {
        const ex = entries.find((e) => e.name === overwritePending.name && !e.is_dir)
        return (
          <Modal title="确认覆盖上传" onClose={() => setOverwritePending(null)} size="sm">
            <p className="mb-4 text-sm opacity-70">
              当前目录已存在同名文件：<span className="break-all font-mono font-medium">{overwritePending.name}</span>
              {ex && (
                <span className="mt-1 block text-xs opacity-60">
                  现有文件 {formatBytes(ex.size)}，新文件 {formatBytes(overwritePending.size)}。
                </span>
              )}
              <span className="mt-1 block text-xs text-warning">⚠️ 覆盖上传将替换旧文件，旧版本不保留（操作会记入审计日志）。</span>
            </p>
            <div className="flex justify-end gap-2">
              <button
                onClick={() => setOverwritePending(null)}
                className="btn btn-sm whitespace-nowrap"
              >
                取消
              </button>
              <button
                onClick={() => {
                  const f = overwritePending
                  setOverwritePending(null)
                  startUpload(f, true)
                }}
                className="btn btn-warning btn-sm whitespace-nowrap"
              >
                覆盖上传
              </button>
            </div>
          </Modal>
        )
      })()}

      {/* 删除二次确认弹窗(2026-12-16 迁统一 Modal: 按钮+遮罩+ESC 三退路) */}
      {confirmState && (
        <Modal title="确认删除" onClose={() => setConfirmState(null)} size="sm">
          <p className="mb-4 text-sm opacity-70">
            确定要删除 <span className="break-all font-mono font-medium">{confirmState.path}</span> 吗？
            <span className="mt-1 block text-xs opacity-60">将移入回收站（保留 30 天，可在回收站页面恢复）。</span>
            {confirmState.kind === 'delete-dir' && !confirmRecursive && (
              <span className="mt-1 block text-xs opacity-60">目录必须为空才能删除；非空目录请勾选递归删除。</span>
            )}
            {confirmState.kind === 'delete-dir' && confirmRecursive && (
              <span className="mt-1 block text-xs text-warning">⚠️ 递归删除将连同目录下所有内容一起移入回收站。</span>
            )}
          </p>
          {confirmState.kind === 'delete-dir' && (
            <label className="mb-4 flex items-center gap-2 text-sm">
              <input
                type="checkbox"
                className="checkbox checkbox-sm"
                checked={confirmRecursive}
                onChange={(e) => setConfirmRecursive(e.target.checked)}
              />
              递归删除(目录非空时也删除)
            </label>
          )}
          <div className="flex justify-end gap-2">
            <button
              onClick={() => setConfirmState(null)}
              className="btn btn-sm whitespace-nowrap"
            >
              取消
            </button>
            <button
              onClick={doDelete}
              disabled={busy}
              className="btn btn-error btn-sm whitespace-nowrap"
            >
              {busy ? '移入回收站…' : '确认删除'}
            </button>
          </div>
          {actionError && (
            <div className="alert alert-error mt-3 text-sm"><span className="break-all">{actionError}</span></div>
          )}
        </Modal>
      )}

      {/* 轻量 Toast(2026-12-16 换肤): 成功/失败即时反馈, 不替代错误横幅 */}
      {toast && (
        <div className="toast toast-top toast-end z-[60] p-4">
          <div className={`alert ${toast.kind === 'success' ? 'alert-success' : 'alert-error'} max-w-xs text-sm shadow-lg`}>
            <span className="break-all">{toast.text}</span>
            <button onClick={() => setToast(null)} className="btn btn-ghost btn-xs shrink-0" aria-label="关闭提示">✕</button>
          </div>
        </div>
      )}
    </div>
  )
}