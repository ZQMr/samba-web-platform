import { useEffect, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { api, AuditEvent } from '../lib/api'
import { useAuth } from '../lib/auth'
import AppHeader from '../components/AppHeader'
import Icon from '../components/icons'

// 审计动作中文标签(2026-12-16 换肤轮 FE-AD1 补齐)。
// 覆盖后端全部落库动作(与 backend grep 核对):
//   api.go: login_success/login_failed/logout/change_password(_failed)/share_list
//   files.go: browse/download/stream_play/stream_download + *_failed(handleFileError)
//   writes.go: mkdir/rename/delete + *_failed(auditWrite)
//   uploads.go: upload_init/upload_chunk/upload_complete/upload_abort
//               + *_failed + upload_init_failed/upload_chunk_failed/
//               upload_complete_failed/upload_abort_failed
//   streamtoken.go: stream_token
//   admin.go: admin_role_create/update/delete/shares/assign/unassign,
//             admin_user_create, admin_password_reset
//   main.go adapters: upload_merge_success/upload_merge_failed,
//             transfer_copy/transfer_move
const ACTION_LABELS: Record<string, string> = {
  // 认证/会话
  login_success: '登录成功',
  login_failed: '登录失败',
  logout: '登出',
  change_password: '修改密码',
  change_password_failed: '修改密码失败',
  // 浏览/下载
  share_list: '共享列表',
  browse: '浏览目录',
  browse_failed: '浏览失败',
  // 搜索(2026-12-21 文件名搜索): 每请求一条, detail 带 q/结果数/truncated/耗时
  search: '文件搜索',
  search_failed: '搜索失败',
  download: '下载',
  download_failed: '下载失败',
  stream_play: '在线播放',
  stream_token: '签发直链',
  stream_download: '直链下载',
  // 写操作
  mkdir: '新建目录',
  mkdir_failed: '新建目录失败',
  rename: '重命名',
  rename_failed: '重命名失败',
  delete: '删除',
  delete_failed: '删除失败',
  // 上传
  upload_init: '上传初始化',
  upload_init_failed: '上传初始化失败',
  upload_chunk: '上传分片',
  upload_chunk_failed: '上传分片失败',
  upload_complete: '上传完成',
  upload_complete_failed: '上传完成失败',
  upload_abort: '上传取消',
  upload_abort_failed: '上传取消失败',
  upload_merge_success: '后台合并成功',
  upload_merge_failed: '后台合并失败',
  // 移动/复制(异步任务终态)
  transfer_copy: '复制',
  transfer_move: '跨共享移动',
  // 管理后台(RBAC)
  admin_role_create: '建角色',
  admin_role_update: '改角色',
  admin_role_delete: '删角色',
  admin_role_shares: '角色授权共享盘',
  admin_role_assign: '给用户加角色',
  admin_role_unassign: '移除用户角色',
  admin_user_create: '建用户',
  admin_password_reset: '重置用户密码',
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
    <div className="min-h-screen bg-base-100">
      <AppHeader
        title="审计日志"
        back={
          <button onClick={() => navigate('/shares')} className="btn btn-ghost btn-sm shrink-0 whitespace-nowrap text-primary hover:underline">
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
            className="select select-bordered select-sm"
          >
            <option value={50}>最近 50 条</option>
            <option value={100}>最近 100 条</option>
            <option value={200}>最近 200 条</option>
            <option value={500}>最近 500 条</option>
          </select>
          <button
            onClick={() => load(limit)}
            className="btn btn-sm whitespace-nowrap"
          >
            刷新
          </button>
        </div>
        {loading && (
          <div className="flex items-center gap-2 opacity-60">
            <span className="loading loading-spinner loading-sm"></span>
            加载中…
          </div>
        )}
        {error && <div className="alert alert-error mb-4 text-sm"><span className="break-all">{error}</span></div>}
        {!loading && !error && events.length === 0 && (
          <div className="py-12 text-center opacity-60">
            <Icon name="clipboard" className="mx-auto mb-2 h-8 w-8" />
            暂无审计记录
          </div>
        )}
        {!loading && !error && events.length > 0 && (
          <div className="overflow-x-auto rounded-lg border border-base-200 bg-base-100 shadow-sm">
            <table className="table table-sm w-full min-w-[640px] text-sm">
              <thead>
                <tr>
                  <th className="whitespace-nowrap">时间</th>
                  <th className="whitespace-nowrap">用户</th>
                  <th className="whitespace-nowrap">动作</th>
                  <th className="whitespace-nowrap">资源</th>
                  <th className="whitespace-nowrap">详情</th>
                  <th className="whitespace-nowrap">IP</th>
                  <th className="whitespace-nowrap">结果</th>
                </tr>
              </thead>
              <tbody>
                {events.map((e, i) => (
                  <tr key={i} className="hover:bg-base-200">
                    <td className="whitespace-nowrap py-2 opacity-60">{fmtTime(e.time)}</td>
                    <td className="whitespace-nowrap py-2">{e.username || '—'}</td>
                    <td className="whitespace-nowrap py-2">{actionLabel(e.action)}</td>
                    <td className="max-w-[160px] truncate py-2 opacity-60" title={e.resource}>
                      {e.resource || '—'}
                    </td>
                    <td className="max-w-[280px] truncate py-2 opacity-50" title={e.detail}>
                      {e.detail || '—'}
                    </td>
                    <td className="whitespace-nowrap py-2 opacity-60">{e.ip || '—'}</td>
                    <td className="whitespace-nowrap py-2">
                      {e.success ? (
                        <span className="badge badge-success badge-outline badge-sm">成功</span>
                      ) : (
                        <span className="badge badge-error badge-sm">失败</span>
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
