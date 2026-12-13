// upload.ts — 分片上传客户端(阶段 3)。
//
// 选型说明(不引第三方库, 原生 fetch + File.slice):
//   - Uppy/FilePond 等功能全但体积 100KB+ 且引入依赖树, MVP 不需要;
//   - 原生方案: File.slice 天然分片, fetch PUT 直传, AbortController 实现暂停,
//     status 接口实现断点续传, 代码量 ~150 行可控;
//   - 并发: 同时传 3 片(局域网带宽利用与服务器压力折中);
//   - hash: 每片 crypto.subtle.digest SHA-256(Web Worker 二期优化, MVP 主线程
//     8MB 片 <100ms 无感)。
//
// 协议(与后端 DESISIONS H 节一致):
//   POST /api/uploads/init {share_id,path,total_size,chunk_count} → uploadId
//   PUT  /api/uploads/{id}/chunks/{index}  body=分片二进制, X-Chunk-Sha256 头
//   GET  /api/uploads/{id}/status → {received,missing}
//   POST /api/uploads/{id}/complete

export const CHUNK_SIZE = 32 * 1024 * 1024 // 32MB, 与后端 ChunkSize 一致(2026-12-09 问题四)
const MAX_CONCURRENT = 3
// 合并轮询窗口(2026-12-13): 10min → 60min。超大文件合并超窗不再报红,
// 转 merging 黄态(见 run() 第 4 步注释)。
export const MERGE_POLL_TIMEOUT_MS = 60 * 60 * 1000

export interface UploadTaskState {
  uploadId: string
  fileName: string
  totalSize: number
  chunkCount: number
  sentChunks: Set<number>
  // merging(2026-12-13): 分片已 100% 送达, 服务器后台合并中 — 不是错误态。
  state: 'pending' | 'uploading' | 'paused' | 'merging' | 'done' | 'error'
  error?: string
}

// 修复(2026-12-09 上传卡 0/1 片): ProgressFn 增加第 4 个参数 err,
// 否则 start() 的 catch 里设置的 task.error 永远传不到 UI, 红框永远空。
export type ProgressFn = (sent: number, total: number, state: UploadTaskState['state'], err?: string) => void

// 修复(2026-12-09 上传卡 0/1 片的真正根因):
// crypto.subtle 只在"安全上下文"(HTTPS / localhost)存在。老大走 http://<host>:8081
// 访问 → 非安全上下文 → crypto.subtle === undefined → sha256Hex 里
// crypto.subtle.digest(...) 直接抛 TypeError, 而它在 putChunk 发 PUT 之前执行,
// 于是 PUT 永远发不出去, Network 里看不到 /chunks/0。
// 兜底: 拿不到 crypto.subtle 时返回空串, 后端 PutChunk 对空 declaredSHA 会跳过
// 校验(uploadservice.go: `if declaredSHA != "" && ...`), 上传照常工作, 只是少了
// 端到端完整性校验(局域网内可接受; 要恢复校验请上 HTTPS)。
async function sha256Hex(buf: ArrayBuffer): Promise<string> {
  if (typeof crypto === 'undefined' || !crypto.subtle) {
    console.warn('[upload] crypto.subtle 不可用(非安全上下文?), 本片跳过 SHA-256 校验')
    return ''
  }
  const digest = await crypto.subtle.digest('SHA-256', buf)
  return Array.from(new Uint8Array(digest)).map((b) => b.toString(16).padStart(2, '0')).join('')
}

async function apiJSON<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(path, { credentials: 'include', ...init })
  if (!res.ok) {
    // 修复(2026-12-09): 提取 Response Body 的 error 文本 + 状态码,
    // 上传失败时红色横幅显示真实原因(如 "permission denied: ..."), 不再干巴巴 0/1 片。
    const body = await res.json().catch(() => ({}))
    const err = new Error(
      body.error ? `HTTP ${res.status}: ${body.error}` : `HTTP ${res.status}`,
    ) as Error & { status?: number }
    err.status = res.status
    throw err
  }
  return res.json()
}

export class ChunkUploader {
  private file: File
  private shareId: string
  private targetPath: string
  private csrfToken: string
  private onProgress: ProgressFn
  private abortCtrl: AbortController | null = null
  private paused = false
  // run() 合并轮询超窗转 merging 时置真(2026-12-13): start() 据此不把任务
  // 覆盖成 done。TS 对 this.task.state 的跨函数窄化不认 run() 里的赋值,
  // 用显式布尔标志绕开(narrowing 只看得到构造时的字面量类型)。
  private mergeTimedOut = false
  private task: UploadTaskState

  constructor(
    file: File,
    shareId: string,
    targetPath: string,
    csrfToken: string,
    onProgress: ProgressFn,
  ) {
    this.file = file
    this.shareId = shareId
    this.targetPath = targetPath
    this.csrfToken = csrfToken
    this.onProgress = onProgress
    this.task = {
      uploadId: '',
      fileName: file.name,
      totalSize: file.size,
      chunkCount: Math.max(1, Math.ceil(file.size / CHUNK_SIZE)),
      sentChunks: new Set(),
      state: 'pending',
    }
  }

  getState(): UploadTaskState {
    return this.task
  }

  pause() {
    this.paused = true
    this.abortCtrl?.abort()
    this.task.state = 'paused'
    this.onProgress(this.task.sentChunks.size, this.task.chunkCount, 'paused')
  }

  async resume() {
    this.paused = false
    await this.run()
  }

  // start 完整流程: init(幂等) → 查 status 补缺片 → 并发传片 → complete。
  // 断点续传: init 返回已有 uploadId 时, status 的 missing 列表就是待传片。
  async start(): Promise<void> {
    this.task.state = 'uploading'
    this.onProgress(0, this.task.chunkCount, 'uploading')
    try {
      await this.run()
      // run() 超时转 merging 时不覆盖成 done(2026-12-13 假红修复)。
      if (!this.mergeTimedOut) {
        this.task.state = 'done'
        this.onProgress(this.task.chunkCount, this.task.chunkCount, 'done')
      }
    } catch (e) {
      if (this.paused) return // pause 触发的 abort 不算错误
      this.task.state = 'error'
      this.task.error = (e as Error).message
      // 修复(2026-12-09): 吞错探测 — 任何异常必须打到 Console, 不再静默。
      console.error('[upload] 上传流程异常:', e)
      // 修复(2026-12-09): 把 error 文本通过第 4 个参数传给 UI, 红框才能显示真实原因。
      this.onProgress(this.task.sentChunks.size, this.task.chunkCount, 'error', this.task.error)
    }
  }

  private async run() {
    // 1. init(幂等: 重复调用返回同一 uploadId)
    const initRes = await apiJSON<{ upload_id: string; received: number[]; missing: number[] }>(
      '/api/uploads/init',
      {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': this.csrfToken },
        body: JSON.stringify({
          share_id: this.shareId,
          path: this.targetPath,
          total_size: this.file.size,
          chunk_count: this.task.chunkCount,
        }),
      },
    )
    this.task.uploadId = initRes.upload_id
    // 服务端已收的片(断点续传: 之前传过的不重传)
    for (const i of initRes.received || []) this.task.sentChunks.add(i)

    // 2. 查 status 拿权威缺失列表(防 init 响应里 received 不全)
    const status = await apiJSON<{ received: number[] | null; missing: number[] | null }>(
      `/api/uploads/${this.task.uploadId}/status`,
    )
    // 修复(2026-12-09 上传卡 0/1 片): 后端 nil slice 序列化成 null,
    // 之前 for..of null 直接 TypeError → 上传静默失败卡 0/N。全部加兜底。
    for (const i of status.received || []) this.task.sentChunks.add(i)
    const missing =
      status.missing && status.missing.length > 0
        ? status.missing
        : this.allChunks().filter((i) => !this.task.sentChunks.has(i))
    // 强制日志探测(2026-12-09): 确认 missing 计算结果, 定位"没发 PUT"到底卡在哪。
    console.log('[upload] init 完成 uploadId=', this.task.uploadId,
      'chunkCount=', this.task.chunkCount,
      'status.received=', status.received, 'status.missing=', status.missing)
    console.log('[upload] 开始遍历缺失分片:', missing)

    // 3. 并发传缺失片(最多 MAX_CONCURRENT 路)
    this.abortCtrl = new AbortController()
    const queue = [...missing]
    const workers = Array.from({ length: Math.min(MAX_CONCURRENT, queue.length) }, async () => {
      while (queue.length > 0) {
        if (this.paused) throw new DOMException('paused', 'AbortError')
        const idx = queue.shift()!
        await this.putChunk(idx)
        this.onProgress(this.task.sentChunks.size, this.task.chunkCount, 'uploading')
      }
    })
    await Promise.all(workers)

    // 4. complete(2026-12-09 review 修复: 合并异步化 — 后端返回 202(merging),
    //    这里轮询 status 等终态 completed/merge_failed。
    //    旧版同步等合并完成会挂死 HTTP 请求(WriteTimeout 300s 必炸)。
    //    2026-12-13 超时假红修复(老大实测 56GB 文件合并超 10min, NAS 上实际成功):
    //    - 轮询窗口 10min → 60min(CIFS 顺序写 ~100MB/s 量级, 1TB 理论上限 ~3h,
    //      60min 覆盖绝大多数真实场景);
    //    - 超窗不再抛错报红 — 转 merging 黄态收尾(分片已 100% 送达, 后端还在
    //      合并, 页面提示稍后刷新; 重复上传反而撞 ErrUploadInProgress 409)。
    await apiJSON(`/api/uploads/${this.task.uploadId}/complete`, {
      method: 'POST',
      headers: { 'X-CSRF-Token': this.csrfToken },
    })
    const deadline = Date.now() + MERGE_POLL_TIMEOUT_MS
    for (;;) {
      const st = await apiJSON<{ state: string }>(
        `/api/uploads/${this.task.uploadId}/status`,
      )
      if (st.state === 'completed') break
      if (st.state === 'merge_failed') throw new Error('merge failed on server (see server log)')
      if (Date.now() > deadline) {
        // 合并仍在进行: 不报红。转 merging 黄态, UI 提示稍后刷新。
        this.mergeTimedOut = true
        this.task.state = 'merging'
        this.onProgress(this.task.chunkCount, this.task.chunkCount, 'merging')
        return
      }
      await new Promise((r) => setTimeout(r, 2000))
    }
    // complete 响应即可能已是 merging(后端幂等), status 确认终态后才算 done。
  }

  private allChunks(): number[] {
    return Array.from({ length: this.task.chunkCount }, (_, i) => i)
  }

  private async putChunk(index: number, retries = 3): Promise<void> {
    const start = index * CHUNK_SIZE
    const end = Math.min(start + CHUNK_SIZE, this.file.size)
    const blob = this.file.slice(start, end)
    const buf = await blob.arrayBuffer()
    // 强制日志探测(2026-12-09): 发 PUT 之前必须打印, 证明控制流走到了这里。
    console.log('准备发送分片:', index, 'Blob大小:', blob.size)
    const hash = await sha256Hex(buf)

    for (let attempt = 0; attempt <= retries; attempt++) {
      try {
        const res = await fetch(`/api/uploads/${this.task.uploadId}/chunks/${index}`, {
          method: 'PUT',
          credentials: 'include',
          headers: {
            'Content-Type': 'application/octet-stream',
            'X-Chunk-Sha256': hash,
            'X-CSRF-Token': this.csrfToken,
          },
          body: buf,
          signal: this.abortCtrl?.signal,
        })
        if (res.ok) {
          this.task.sentChunks.add(index)
          return
        }
        if (res.status === 409 && attempt < retries) {
          // checksum mismatch 或服务端片损坏 → 重传该片
          continue
        }
        const body = await res.json().catch(() => ({}))
        throw new Error(body.error || `chunk ${index}: HTTP ${res.status}`)
      } catch (e) {
        if (this.paused || (e as Error).name === 'AbortError') throw e
        if (attempt === retries) throw new Error(`chunk ${index} failed after ${retries + 1} attempts: ${(e as Error).message}`)
        // 网络错误退避重试
        await new Promise((r) => setTimeout(r, 500 * (attempt + 1)))
      }
    }
  }
}