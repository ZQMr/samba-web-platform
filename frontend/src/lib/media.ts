// media.ts — 多媒体预览与本地播放器直链工具(2026-12-11 新增)。
//
// 职责:
//   1. 按文件后缀分类(视频/音频/图片/文本), 决定文件列表渲染哪些按钮;
//   2. 生成 M3U 播放列表文本(本地播放器场景: 浏览器无法直接唤起 .exe,
//      用 M3U + 带 token 的直链交给 PotPlayer/VLC 打开);
//   3. 触发 M3U 下载(浏览器端生成 Blob 下载)。
//
// 安全说明:
//   - M3U 里的 URL 带 stream token(HMAC 签名+2h 时效), 本地播放器无需
//     浏览器 Cookie 即可鉴权下载;
//   - 文本预览组件必须严格 XSS 转义(用 <pre> + React 文本节点, 绝不
//     dangerouslySetInnerHTML)。

export type MediaKind = 'video' | 'audio' | 'image' | 'text' | null

const VIDEO_EXTS = new Set([
  'mp4', 'mkv', 'avi', 'mov', 'wmv', 'flv', 'webm', 'm4v', 'mpg', 'mpeg', 'ts', 'rmvb', '3gp',
])
const AUDIO_EXTS = new Set([
  'mp3', 'flac', 'wav', 'aac', 'ogg', 'oga', 'm4a', 'wma', 'ape', 'opus', 'dsf', 'dff',
])
const IMAGE_EXTS = new Set([
  'jpg', 'jpeg', 'png', 'gif', 'webp', 'bmp', 'svg', 'ico', 'avif',
])
const TEXT_EXTS = new Set([
  'txt', 'md', 'json', 'yaml', 'yml', 'log', 'csv', 'xml', 'ini', 'conf',
  'js', 'ts', 'tsx', 'jsx', 'py', 'go', 'rs', 'c', 'cpp', 'h', 'sh', 'sql', 'toml',
])

// 文本预览大小上限: 5MB(超过只给下载, 不内联预览, 防浏览器卡死)
export const TEXT_PREVIEW_MAX = 5 * 1024 * 1024

export function extOf(name: string): string {
  const i = name.lastIndexOf('.')
  return i >= 0 ? name.slice(i + 1).toLowerCase() : ''
}

/** 按后缀分类文件; 不认识的返回 null(不渲染媒体按钮)。 */
export function mediaKind(name: string): MediaKind {
  const ext = extOf(name)
  if (VIDEO_EXTS.has(ext)) return 'video'
  if (AUDIO_EXTS.has(ext)) return 'audio'
  if (IMAGE_EXTS.has(ext)) return 'image'
  if (TEXT_EXTS.has(ext)) return 'text'
  return null
}

/** 该文件能否在浏览器内预览(图片/文本/音视频均可; 文本受大小限制)。 */
export function canPreview(kind: MediaKind, size: number): boolean {
  if (kind === 'text') return size < TEXT_PREVIEW_MAX
  return kind === 'image' || kind === 'video' || kind === 'audio'
}

/**
 * 生成标准 M3U8 播放列表文本(UTF-8)。
 * #EXTM3U 头 + 单条目; URL 为带 token 的完整直链(绝对或相对均可,
 * 本地播放器对相对路径解析基于 M3U 文件位置, 这里给绝对 URL 最稳)。
 */
export function buildM3U(absUrl: string, title: string): string {
  // M3U 条目格式: #EXTINF:<秒>,<标题> 换行 <URL>
  // 标题里的逗号/换行按规范转义(防播放列表解析错乱)
  const safeTitle = title.replace(/,/g, '\\,').replace(/[\r\n]+/g, ' ')
  return ['#EXTM3U', `#EXTINF:-1,${safeTitle}`, absUrl, ''].join('\n')
}

/**
 * 浏览器端触发 M3U 文件下载(Blob + a[download])。
 * 文件名: <原标题>.m3u8(UTF-8 编码, BOM 可选 — PotPlayer/VLC 都认无 BOM UTF-8)。
 */
export function downloadM3U(m3uText: string, baseName: string) {
  const blob = new Blob([m3uText], { type: 'audio/x-mpegurl;charset=utf-8' })
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = `${baseName}.m3u8`
  document.body.appendChild(a)
  a.click()
  document.body.removeChild(a)
  setTimeout(() => URL.revokeObjectURL(url), 1000)
}

/**
 * 把后端返回的相对直链(/api/shares/...)拼成当前站点绝对 URL。
 * 本地播放器(PotPlayer/VLC)拿到相对路径无法解析, 必须绝对 URL。
 */
export function toAbsoluteUrl(relUrl: string): string {
  if (/^https?:\/\//i.test(relUrl)) return relUrl
  return window.location.origin + relUrl
}