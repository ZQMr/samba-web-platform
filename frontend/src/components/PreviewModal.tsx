// PreviewModal.tsx — 文件在线预览弹窗(2026-12-11 新增; 2026-12-16 换肤;
// 2026-12-16 新增网页播放进度记忆/断点续播)。
//
// 支持: 图片(<img>)、文本/代码(<pre> 严格 XSS 转义)、视频(<video controls>)、
// 音频(<audio controls>)。src 一律走带 Cookie 的下载接口(同源自动带 cookie,
// 无需凭据参数); 视频/音频 src 另附 mode=stream(2026-12-21: 在线播放语义,
// 后端记 stream_play 审计并 inline 呈现, 与真正下载区分, 见 downloadUrl 处注释)。
//
// 安全:
//   - 文本预览用 React 文本节点渲染(<pre>{content}</pre>), 绝不
//     dangerouslySetInnerHTML — XSS 天然免疫;
//   - 大文本(>5MB)不内联(调用方已拦截, 这里再兜底一层);
//   - 关闭弹窗时 revoke objectURL / 清空 src, 防内存泄漏与后台继续下载。
//
// 网页播放进度记忆(2026-12-16, 仅 video/audio):
//   - 打开时 GET /api/shares/{id}/progress 读上次位置; loadedmetadata 后
//     若 0 < position < duration-2 则跳转续播, 提示"已从上次 mm:ss 继续播放"
//     + "从头播放"按钮(置 0 并保存 0);
//   - timeupdate 节流保存(≥5s 一次); pause/弹窗关闭/组件卸载时再存一次
//     (fetch keepalive); 播放到 ≥95% 视为播完, 保存 0(后端删行), 下次从头播;
//   - 保存失败静默忽略(不打断播放, 不弹错误条);
//   - 文本/图片预览不走进度逻辑; 本地播放 M3U 不追踪(不在范围)。
//
// 弹窗外壳统一走 components/Modal(size=lg): 三退路(✕/遮罩/ESC) +
// max-h 内滚 + 375px w-full max-w-* 不溢出。

import { useEffect, useRef, useState } from 'react'
import { api } from '../lib/api'
import { extOf, TEXT_PREVIEW_MAX } from '../lib/media'
import Modal from './Modal'

export interface PreviewTarget {
  /** 共享 ID */
  shareId: string
  /** 文件相对路径 */
  path: string
  /** 文件名(展示用) */
  name: string
  /** 字节大小 */
  size: number
  /** media.ts 分类结果 */
  kind: 'video' | 'audio' | 'image' | 'text'
}

/** 进度保存节流间隔(毫秒): timeupdate 每 5s 最多发一次 PUT。 */
const PROGRESS_SAVE_INTERVAL_MS = 5000
/** 续播判定的结尾保护(秒): position 距 duration 不足 2s 视为接近结尾, 不跳。 */
const RESUME_TAIL_GUARD_SEC = 2

/** 秒 → mm:ss(≥1h 显示 h:mm:ss), 供"已从上次继续播放"提示。 */
function fmtSec(s: number): string {
  const t = Math.max(0, Math.floor(s))
  const h = Math.floor(t / 3600)
  const m = Math.floor((t % 3600) / 60)
  const sec = t % 60
  const mm = h > 0 ? String(m).padStart(2, '0') : String(m)
  const ss = String(sec).padStart(2, '0')
  return h > 0 ? `${h}:${mm}:${ss}` : `${mm}:${ss}`
}

export default function PreviewModal({ target, onClose }: { target: PreviewTarget; onClose: () => void }) {
  const [text, setText] = useState<string | null>(null)
  const [loading, setLoading] = useState(target.kind === 'text')
  const [err, setErr] = useState('')
  const objectUrlRef = useRef<string>('')

  // ---- 网页播放进度状态(仅 video/audio) ----
  const isAv = target.kind === 'video' || target.kind === 'audio'
  const mediaElRef = useRef<HTMLMediaElement | null>(null)
  const [resumeFrom, setResumeFrom] = useState<number | null>(null) // 已续播的位置(提示用)
  const progressRef = useRef({ position: 0, duration: 0, csrf: '', savedAt: 0, resumed: false, done: false })

  const downloadUrl = `/api/shares/${encodeURIComponent(target.shareId)}/download?path=${encodeURIComponent(target.path)}`
  // 网页播放流地址(2026-12-21): <video>/<audio> 专用, 附 mode=stream 让后端
  // 按"在线播放"记审计(stream_play)并 inline 呈现, 与真正下载(下载按钮/
  // 图片/文本预览仍走 downloadUrl, 后端默认 attachment+download)语义分离。
  // 权限/路径/错误/进度记忆逻辑零改动。
  const streamUrl = `${downloadUrl}&mode=stream`

  // 文本预览: fetch 正文(带 cookie); 图片/音视频直接给 src, 不用 fetch
  useEffect(() => {
    if (target.kind !== 'text') return
    if (target.size >= TEXT_PREVIEW_MAX) {
      setErr('文件超过 5MB, 不支持内联预览, 请下载查看')
      setLoading(false)
      return
    }
    let cancelled = false
    setLoading(true)
    setErr('')
    fetch(downloadUrl, { credentials: 'include' })
      .then(async (res) => {
        if (!res.ok) throw new Error(`HTTP ${res.status}`)
        const t = await res.text()
        if (!cancelled) setText(t)
      })
      .catch((e: unknown) => {
        if (!cancelled) setErr(e instanceof Error ? e.message : '加载失败')
      })
      .finally(() => {
        if (!cancelled) setLoading(false)
      })
    return () => {
      cancelled = true
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [target.shareId, target.path, target.kind])

  // ---- 进度保存(节流 + keepalive; 失败静默) ----
  const saveProgress = (force: boolean) => {
    const st = progressRef.current
    if (!isAv || st.done) return // 播完已重置, 不再保存
    const now = Date.now()
    if (!force && now - st.savedAt < PROGRESS_SAVE_INTERVAL_MS) return
    if (st.position <= 0) return // 从未播动过, 不存
    st.savedAt = now
    const csrf = st.csrf
    if (!csrf) return // CSRF 还没拿到(会话异常), 跳过本轮
    api.progressPut(
      target.shareId,
      { path: target.path, position_sec: st.position, duration_sec: st.duration },
      csrf,
    ).catch(() => {
      /* 静默忽略: 保存失败不打断播放 */
    })
  }

  // ---- 打开时: 拉 CSRF token + 上次进度(仅 video/audio) ----
  useEffect(() => {
    if (!isAv) return
    let cancelled = false
    // CSRF token(PUT 需要); 拿不到则保存静默降级为不保存
    api.csrf().then((r) => {
      if (!cancelled) progressRef.current.csrf = r.token
    }).catch(() => {})
    // 上次进度
    api.progressGet(target.shareId, target.path).then((p) => {
      if (cancelled) return
      progressRef.current.duration = p.duration_sec || 0
      progressRef.current.position = p.position_sec || 0
    }).catch(() => {
      /* 读进度失败静默: 从头播 */
    })
    return () => {
      cancelled = true
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [target.shareId, target.path, isAv])

  // ---- loadedmetadata: 续播判定 + 挂媒体事件 ----
  const handleLoadedMetadata = () => {
    const el = mediaElRef.current
    if (!el || !isAv) return
    const st = progressRef.current
    if (el.duration && Number.isFinite(el.duration)) st.duration = el.duration
    const pos = st.position
    // 0 < position < duration - 2 才续播(接近结尾不跳, 防直接跳完)
    if (pos > 0 && (st.duration <= 0 || pos < st.duration - RESUME_TAIL_GUARD_SEC)) {
      try {
        el.currentTime = pos
        st.resumed = true
        setResumeFrom(pos)
      } catch {
        /* seek 失败(媒体未就绪等): 忽略, 从头播 */
      }
    }
  }

  // ---- timeupdate: 记录位置 + 节流保存 + 播完重置 ----
  const handleTimeUpdate = () => {
    const el = mediaElRef.current
    if (!el || !isAv) return
    const st = progressRef.current
    st.position = el.currentTime
    if (el.duration && Number.isFinite(el.duration) && el.duration > 0) {
      st.duration = el.duration
      // 播放到 ≥95% 视为播完: 保存 0(后端删行), 下次从头播
      if (el.currentTime >= el.duration * 0.95 && !st.done) {
        st.done = true
        setResumeFrom(null)
        const csrf = st.csrf
        if (csrf) {
          api.progressPut(target.shareId, { path: target.path, position_sec: 0, duration_sec: el.duration }, csrf)
            .catch(() => {})
        }
        return
      }
    }
    saveProgress(false)
  }

  // ---- pause / 弹窗关闭 / 卸载: 强制保存一次(keepalive 尽力) ----
  const handlePause = () => saveProgress(true)

  const handleClose = () => {
    saveProgress(true)
    onClose()
  }

  // ---- "从头播放"按钮: 置 0 并保存 0 ----
  const playFromStart = () => {
    const el = mediaElRef.current
    const st = progressRef.current
    st.position = 0
    st.done = false
    st.resumed = false
    setResumeFrom(null)
    if (el) {
      try {
        el.currentTime = 0
      } catch {
        /* ignore */
      }
    }
    if (st.csrf) {
      api.progressPut(target.shareId, { path: target.path, position_sec: 0, duration_sec: st.duration }, st.csrf)
        .catch(() => {})
    }
  }

  // 卸载/关闭时清理 objectURL(视频/音频用 blob 时) + 最后保存一次进度
  useEffect(() => {
    return () => {
      if (objectUrlRef.current) {
        URL.revokeObjectURL(objectUrlRef.current)
        objectUrlRef.current = ''
      }
      saveProgress(true)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  const renderBody = () => {
    switch (target.kind) {
      case 'image':
        return (
          <img
            src={downloadUrl}
            alt={target.name}
            className="mx-auto max-h-[70vh] max-w-full rounded"
          />
        )
      case 'video':
        return (
          <video
            ref={(el: HTMLVideoElement | null) => { mediaElRef.current = el }}
            src={streamUrl}
            controls
            autoPlay
            className="mx-auto max-h-[70vh] w-full rounded bg-black"
            onLoadedMetadata={handleLoadedMetadata}
            onTimeUpdate={handleTimeUpdate}
            onPause={handlePause}
          />
        )
      case 'audio':
        return (
          <div className="py-8">
            <audio
              ref={(el: HTMLAudioElement | null) => { mediaElRef.current = el }}
              src={streamUrl}
              controls
              autoPlay
              className="w-full"
              onLoadedMetadata={handleLoadedMetadata}
              onTimeUpdate={handleTimeUpdate}
              onPause={handlePause}
            />
          </div>
        )
      case 'text':
        if (loading) return <div className="py-8 text-center opacity-60">加载中…</div>
        if (err) return <div className="py-8 text-center text-error">{err}</div>
        return (
          <pre className="max-h-[70vh] overflow-auto rounded bg-neutral p-4 text-sm leading-relaxed text-neutral-content">
            {text}
          </pre>
        )
    }
  }

  const ext = extOf(target.name)

  return (
    <Modal
      title={
        <span className="flex min-w-0 items-center gap-2">
          <span className="truncate" title={target.path}>{target.name}</span>
          {ext && (
            <span className="badge badge-ghost badge-sm shrink-0">
              {ext.toUpperCase()}
            </span>
          )}
        </span>
      }
      onClose={handleClose}
      size="lg"
    >
      <div className="mb-3 flex flex-wrap items-center justify-end gap-2">
        {isAv && resumeFrom !== null && (
          <>
            <span className="text-xs opacity-70 whitespace-nowrap">
              已从上次 {fmtSec(resumeFrom)} 继续播放
            </span>
            <button
              type="button"
              className="btn btn-xs whitespace-nowrap"
              onClick={playFromStart}
            >
              从头播放
            </button>
          </>
        )}
        <a
          href={downloadUrl}
          className="btn btn-xs whitespace-nowrap"
          download
        >
          下载
        </a>
      </div>
      {renderBody()}
    </Modal>
  )
}
