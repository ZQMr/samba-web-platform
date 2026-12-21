// pages/Search.tsx — 文件/目录名搜索页(2026-12-21 新增, feat/file-search)。
//
// 入口: AppHeader「搜索」(全局) 或 Files 页搜索入口(/search?share=<id>,
// 默认勾选"仅当前共享", 可取消切全局)。
// 交互契约: 显式提交(回车/搜索按钮), 绝不每键请求后端; 重新提交时
// AbortController 取消上一次在途请求(防旧结果覆盖新结果, 卸载时同样取消)。
// 结果: 目录命中 → 跳 /files/<shareId>?path=<相对路径>; 文件命中 → 能预览
// 走 PreviewModal(复用 Files 页同款, 含断点续播), 不能预览走下载通道。
// 错误: 复用 Files 页 errorText 映射(400/403/404/500 展示原文); 401 由
// api 层 setSessionExpiredHandler 清用户跳登录(现有机制, 零新代码)。
// 布局: 表格统一 overflow-x-auto + min-w 包裹, 长路径 break-all, 375px
// 零横向溢出、无竖排(与全站移动端铁律一致)。
import { useCallback, useEffect, useRef, useState } from 'react'
import { useNavigate, useSearchParams } from 'react-router-dom'
import { api } from '../lib/api'
import type { SearchHit } from '../lib/api'
import AppHeader from '../components/AppHeader'
import Icon from '../components/icons'
import PreviewModal from '../components/PreviewModal'
import type { PreviewTarget } from '../components/PreviewModal'
import { formatBytes } from '../lib/format'
import { mediaKind, canPreview } from '../lib/media'
import { errorText, fileIcon, fileIconCls } from './Files'

// 关键字去空格后的长度上限(与后端 SearchQueryMaxLen 一致; 超限前端直接
// 提示, 不发请求 — 后端仍会独立校验, 这里只是省一次往返)。
const MAX_Q = 100

export default function SearchPage() {
  const navigate = useNavigate()
  const [searchParams] = useSearchParams()
  // 当前共享范围(Files 页搜索入口带入): 有值时默认"仅当前共享"可切换。
  const scopeShare = (searchParams.get('share') ?? '').trim()
  const [input, setInput] = useState('')
  const [scoped, setScoped] = useState(scopeShare !== '')
  const [loading, setLoading] = useState(false)
  const [results, setResults] = useState<SearchHit[]>([])
  const [truncated, setTruncated] = useState(false)
  const [scanned, setScanned] = useState(0)
  const [searched, setSearched] = useState(false)
  const [err, setErr] = useState('')
  const [preview, setPreview] = useState<PreviewTarget | null>(null)
  const abortRef = useRef<AbortController | null>(null)

  // 卸载清理: 取消在途请求(防组件已卸载后 setState)
  useEffect(() => () => abortRef.current?.abort(), [])

  const submit = useCallback(() => {
    const q = input.trim()
    const len = Array.from(q).length // 按 rune 计, 与后端 utf8.RuneCount 口径一致
    if (len < 1 || len > MAX_Q) {
      setErr(len < 1 ? '请输入搜索关键字' : `关键字不能超过 ${MAX_Q} 个字符`)
      return
    }
    // 请求清理: 取消上一次在途请求, 防旧响应后到覆盖新结果
    abortRef.current?.abort()
    const ac = new AbortController()
    abortRef.current = ac
    setErr('')
    setLoading(true)
    api
      .search(q, scoped && scopeShare ? scopeShare : undefined, ac.signal)
      .then((r) => {
        if (ac.signal.aborted) return
        setResults(r.results ?? [])
        setTruncated(r.truncated)
        setScanned(r.scanned)
        setSearched(true)
      })
      .catch((e: unknown) => {
        if (ac.signal.aborted) return // 主动取消的旧请求 — 不展示错误
        const err2 = e as { message?: string; status?: number }
        setResults([])
        setTruncated(false)
        setScanned(0)
        setSearched(true)
        setErr(errorText(err2.status ?? null, err2.message || ''))
      })
      .finally(() => {
        if (!ac.signal.aborted) setLoading(false)
      })
  }, [input, scoped, scopeShare])

  const downloadUrl = (h: SearchHit) =>
    `/api/shares/${encodeURIComponent(h.share_id)}/download?path=${encodeURIComponent(h.path)}`

  // 目录命中 → Files 页对应共享路径; 文件命中 → 能预览则预览, 不能则下载。
  const openHit = (h: SearchHit) => {
    if (h.is_dir) {
      navigate(`/files/${encodeURIComponent(h.share_id)}?path=${encodeURIComponent(h.path)}`)
      return
    }
    const kind = mediaKind(h.name)
    if (kind && canPreview(kind, h.size)) {
      setPreview({ shareId: h.share_id, path: h.path, name: h.name, size: h.size, kind })
      return
    }
    window.open(downloadUrl(h), '_blank')
  }

  const fmtDate = (h: SearchHit) => {
    if (h.is_dir || !h.mod_time || h.mod_time.startsWith('0001')) return '-'
    const d = new Date(h.mod_time)
    if (isNaN(d.getTime())) return '-'
    return d.toLocaleString('zh-CN', {
      year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit',
    })
  }

  return (
    <div className="min-h-screen bg-base-100">
      <AppHeader
        title="搜索"
        back={
          <button onClick={() => navigate(-1)} className="btn btn-ghost btn-sm shrink-0 whitespace-nowrap text-primary hover:underline">
            ← 返回
          </button>
        }
      />

      <main className="mx-auto max-w-5xl p-4 md:p-6">
        {/* 搜索表单: 输入框 + 范围切换(仅带 share 参数时显示) + 提交按钮。
            显式提交(回车/按钮), 不做每键请求。 */}
        <form
          onSubmit={(e) => { e.preventDefault(); submit() }}
          className="mb-4 flex flex-wrap items-center gap-2"
        >
          <input
            value={input}
            onChange={(e) => setInput(e.target.value)}
            placeholder="搜索文件或目录名, 支持 *.mp4 通配符"
            className="input input-bordered input-sm min-w-0 flex-1"
            aria-label="搜索关键字"
          />
          {scopeShare && (
            <label className="flex shrink-0 cursor-pointer items-center gap-1.5 whitespace-nowrap text-sm">
              <input
                type="checkbox"
                className="checkbox checkbox-sm"
                checked={scoped}
                onChange={(e) => setScoped(e.target.checked)}
              />
              仅当前共享
            </label>
          )}
          <button
            type="submit"
            className="btn btn-primary btn-sm shrink-0 gap-1 whitespace-nowrap"
            disabled={loading}
          >
            {loading ? (
              <span className="loading loading-spinner loading-xs"></span>
            ) : (
              <Icon name="search" className="h-3.5 w-3.5" />
            )}
            搜索
          </button>
        </form>

        {err && (
          <div className="alert alert-error mb-4 text-sm">
            <span className="break-all">{err}</span>
          </div>
        )}
        {truncated && !err && (
          <div className="alert alert-warning mb-4 text-sm">
            <span className="break-all">结果已截断（扫描达到上限），可添加关键字缩小范围。</span>
          </div>
        )}

        {loading && (
          <div className="flex items-center gap-2 opacity-60">
            <span className="loading loading-spinner loading-sm"></span>
            搜索中…
          </div>
        )}

        {!loading && searched && !err && results.length === 0 && (
          <div className="py-10 text-center opacity-60">
            <Icon name="search" className="mx-auto mb-2 h-8 w-8" />
            未找到匹配结果
          </div>
        )}

        {results.length > 0 && (
          <>
            <div className="mb-2 text-xs opacity-60">
              {results.length} 条结果 · 已扫描 {scanned} 项
              {truncated ? ' · 已截断' : ''} · 范围:{' '}
              {scoped && scopeShare ? `仅 ${scopeShare}` : '全局(可读共享)'}
            </div>
            <div className="overflow-x-auto rounded-lg border border-base-200 bg-base-100 shadow-sm">
              <table className="table table-sm w-full min-w-[640px]">
                <thead>
                  <tr>
                    <th className="whitespace-nowrap text-sm">名称</th>
                    <th className="whitespace-nowrap text-sm">共享</th>
                    <th className="whitespace-nowrap text-sm">路径</th>
                    <th className="whitespace-nowrap text-right text-sm">大小</th>
                    <th className="whitespace-nowrap text-right text-sm">修改时间</th>
                    <th className="whitespace-nowrap text-right text-sm">操作</th>
                  </tr>
                </thead>
                <tbody>
                  {results.map((h) => (
                    <tr key={`${h.share_id}:${h.path}`} className="hover:bg-base-200">
                      <td className="py-2">
                        <button
                          onClick={() => openHit(h)}
                          className="flex items-center gap-2 break-all text-left text-primary hover:underline"
                          title={h.is_dir ? '打开目录' : '预览/下载'}
                        >
                          <Icon name={fileIcon(h)} className={`h-4 w-4 shrink-0 ${fileIconCls(h)}`} />
                          <span>{h.name}</span>
                        </button>
                      </td>
                      <td className="whitespace-nowrap py-2 text-sm">
                        <span className="badge badge-ghost badge-sm whitespace-nowrap">{h.share_name}</span>
                      </td>
                      <td className="max-w-[220px] py-2">
                        <span className="break-all text-xs opacity-60">{h.path}</span>
                      </td>
                      <td className="whitespace-nowrap py-2 text-right text-sm opacity-60">
                        {h.is_dir ? '-' : formatBytes(h.size)}
                      </td>
                      <td className="whitespace-nowrap py-2 text-right text-sm opacity-60">
                        {fmtDate(h)}
                      </td>
                      <td className="py-2 text-right">
                        {!h.is_dir && (
                          <button
                            onClick={() => window.open(downloadUrl(h), '_blank')}
                            className="btn btn-xs gap-1 whitespace-nowrap"
                            title="下载该文件"
                          >
                            <Icon name="download" className="h-3 w-3" />
                            下载
                          </button>
                        )}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </>
        )}

        {!searched && !err && !loading && (
          <div className="py-10 text-center text-sm opacity-60">
            输入关键字后回车或点「搜索」— 在你有权访问的共享内搜索文件与目录名。
          </div>
        )}
      </main>

      {/* 预览弹窗(复用 PreviewModal: 图片/文本/音视频 + 断点续播, 零新逻辑) */}
      {preview && <PreviewModal target={preview} onClose={() => setPreview(null)} />}
    </div>
  )
}
