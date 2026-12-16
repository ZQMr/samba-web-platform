// PreviewModal.tsx — 文件在线预览弹窗(2026-12-11 新增; 2026-12-16 换肤)。
//
// 支持: 图片(<img>)、文本/代码(<pre> 严格 XSS 转义)、视频(<video controls>)、
// 音频(<audio controls>)。src 一律指向带 Cookie 的正常下载接口
// (同源 fetch 自动带 cookie, 无需 token)。
//
// 安全:
//   - 文本预览用 React 文本节点渲染(<pre>{content}</pre>), 绝不
//     dangerouslySetInnerHTML — XSS 天然免疫;
//   - 大文本(>5MB)不内联(调用方已拦截, 这里再兜底一层);
//   - 关闭弹窗时 revoke objectURL / 清空 src, 防内存泄漏与后台继续下载。
//
// 弹窗外壳统一走 components/Modal(size=lg): 三退路(✕/遮罩/ESC) +
// max-h 内滚 + 375px w-full max-w-* 不溢出。

import { useEffect, useRef, useState } from 'react'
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

export default function PreviewModal({ target, onClose }: { target: PreviewTarget; onClose: () => void }) {
  const [text, setText] = useState<string | null>(null)
  const [loading, setLoading] = useState(target.kind === 'text')
  const [err, setErr] = useState('')
  const objectUrlRef = useRef<string>('')

  const downloadUrl = `/api/shares/${encodeURIComponent(target.shareId)}/download?path=${encodeURIComponent(target.path)}`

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

  // 卸载/关闭时清理 objectURL(视频/音频用 blob 时)
  useEffect(() => {
    return () => {
      if (objectUrlRef.current) {
        URL.revokeObjectURL(objectUrlRef.current)
        objectUrlRef.current = ''
      }
    }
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
            src={downloadUrl}
            controls
            autoPlay
            className="mx-auto max-h-[70vh] w-full rounded bg-black"
          />
        )
      case 'audio':
        return (
          <div className="py-8">
            <audio src={downloadUrl} controls autoPlay className="w-full" />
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
      onClose={onClose}
      size="lg"
    >
      <div className="mb-3 flex justify-end">
        <a
          href={downloadUrl}
          className="btn btn-xs"
          download
        >
          下载
        </a>
      </div>
      {renderBody()}
    </Modal>
  )
}
