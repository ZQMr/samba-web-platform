// API 基础封装: 统一带 cookie(同源), 401 时跳转登录。
const BASE = ''

export interface DiskUsage {
  total_bytes: number
  used_bytes: number
  free_bytes: number
  // 底层存储池标识(2026-12-21): 后端解析结果, 统计条据此对同池共享去重。
  // 空/缺失 = 无法可靠区分, 该共享各自独立计入。
  pool_key?: string
}

export interface ShareView {
  share_id: string
  name: string
  mount_point: string
  read_only: boolean
  online: boolean
  can_write: boolean
  storage_pool?: string
  disk_usage?: DiskUsage
}

export interface Me {
  user_id: string
  username: string
  expires_at: string
  ip?: string
  is_admin?: boolean
  roles?: string[]
  must_change_password?: boolean
}

// ---- RBAC 管理接口类型(2026-12-11) ----

export interface RoleShareGrant {
  role_id?: string
  share_id: string
  can_read: boolean
  can_write: boolean
  // 目录级 ACL(2026-12-11): "/"=整盘(默认); "/MUSIC"=仅限该子树。
  allowed_path?: string
}

export interface RoleView {
  id: string
  name: string
  display_name: string
  description: string
  is_builtin: boolean
  shares: RoleShareGrant[]
}

export interface UserView {
  id: string
  username: string
  display_name: string
  auth_source: string
  status: string
  must_change_password?: boolean
  created_at: string
  roles: string[]
}

export interface AuditEvent {
  time: string
  username: string
  action: string
  resource: string
  detail: string
  ip: string
  success: boolean
}

export interface FileEntry {
  name: string
  size: number
  // mod_time: 目录/符号链接为 null(后端 ListDir 跳过 e.Info, 省 CIFS N+1);
  // 普通文件为真实 ISO 时间。formatDate 对 null/非法/年份<=1970 显示 "—"。
  mod_time: string | null
  is_dir: boolean
}

export interface ShareUsageItem {
  share_id: string
  disk_usage?: DiskUsage | null
}

export interface DirListing {
  share_id: string
  path: string
  entries: FileEntry[]
  disk_usage?: DiskUsage
}

// ---- 文件/目录名搜索(2026-12-21, feat/file-search) ----
// 命中项: path 是共享内相对路径(不带前导斜杠), 后端绝不返回绝对挂载路径。
export interface SearchHit {
  share_id: string
  share_name: string
  path: string
  name: string
  size: number
  mod_time: string
  is_dir: boolean
  can_write: boolean
}

export interface SearchResponse {
  query: string
  share_id: string
  results: SearchHit[]
  // truncated=true 表示触达扫描上限(超时/条目/深度/结果数), 结果不完整。
  truncated: boolean
  scanned: number
}

// 回收站条目(Soft Delete, 2026-12-12)
export interface TrashItem {
  id: string
  share_id: string
  original_path: string
  deleted_at: string
  size: number
  is_dir: boolean
}

// 网页播放进度(断点续播, 2026-12-16)
export interface PlaybackProgress {
  position_sec: number
  duration_sec: number
}

// 移动/复制异步任务(2026-12-16)
export interface TransferTask {
  id: string
  mode: 'copy' | 'move'
  src_share_id: string
  src_path: string
  dst_share_id: string
  dst_path: string
  name: string
  is_dir: boolean
  state: 'running' | 'completed' | 'failed'
  bytes_done: number
  bytes_total: number
  entries_done: number
  entries_total: number
  error?: string
  created_at: string
  updated_at: string
  finished_at?: string
}

// FE-RT2(2026-12-16 换肤轮): 会话过期处理。
// api 层 401 时: 清掉 auth 里的 user(路由守卫随即把页面弹回 /login),
// 避免"会话死了页面还杵着"的脑死亡状态; 错误照常抛出保留原文展示。
// 登录页自身的 /api/auth/login 401(密码错误)不走这里 — 那条路径由
// Login.tsx 的 try/catch 直接显示错误, 不会循环跳转(此时本来就在 /login)。
let onSessionExpired: (() => void) | null = null

/** auth.tsx 注入: 401 时清 user 状态的回调。 */
export function setSessionExpiredHandler(fn: (() => void) | null) {
  onSessionExpired = fn
}

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(BASE + path, {
    credentials: 'include',
    headers: { 'Content-Type': 'application/json', ...(init?.headers || {}) },
    ...init,
  })
  if (res.status === 401) {
    // 会话失效 → 清 user 状态 + 跳登录(路由守卫兜底), 同时抛错保留展示
    if (onSessionExpired) onSessionExpired()
    throw new Error('unauthorized')
  }
  if (!res.ok) {
    const body = await res.json().catch(() => ({}))
    const err = new Error(body.error || `HTTP ${res.status}`) as Error & { status?: number }
    err.status = res.status
    throw err
  }
  return res.json()
}

export const api = {
  login: (username: string, password: string) =>
    request<{ user: { username: string }; expires_at: string }>('/api/auth/login', {
      method: 'POST',
      body: JSON.stringify({ username, password }),
    }),

  logout: () => request<{ status: string }>('/api/auth/logout', { method: 'POST' }),

  me: () => request<Me>('/api/me'),

  shares: () => request<{ shares: ShareView[] }>('/api/shares'),

  // 轻量容量轮询(2026-12-13): 只返回 {share_id, disk_usage}, 前端每 5s 拉一次。
  sharesUsage: () => request<{ usages: ShareUsageItem[] }>('/api/shares/usage'),

  files: (shareId: string, path: string) =>
    request<DirListing>(`/api/shares/${shareId}/files?path=${encodeURIComponent(path)}`),

  // ---- 文件/目录名搜索(2026-12-21, feat/file-search) ----
  // q: 去空格后 1~100 字符; shareId 缺省 = 全局搜索(只扫用户可读共享);
  // limit 不传(后端默认 50, 上限 200)。signal 用于重新提交时取消上一次
  // 在途请求(防旧结果覆盖新结果/请求堆积)。
  search: (q: string, shareId?: string, signal?: AbortSignal) => {
    const p = new URLSearchParams()
    p.set('q', q)
    if (shareId) p.set('share_id', shareId)
    return request<SearchResponse>(`/api/search?${p.toString()}`, signal ? { signal } : undefined)
  },

  // ---- 写操作(阶段 2b): 都带 CSRF token ----
  mkdir: (shareId: string, path: string, csrfToken: string) =>
    request<{ status: string }>(`/api/shares/${shareId}/mkdir`, {
      method: 'POST',
      headers: { 'X-CSRF-Token': csrfToken },
      body: JSON.stringify({ path }),
    }),

  rename: (shareId: string, oldPath: string, newPath: string, csrfToken: string) =>
    request<{ status: string }>(`/api/shares/${shareId}/rename`, {
      method: 'POST',
      headers: { 'X-CSRF-Token': csrfToken },
      body: JSON.stringify({ old_path: oldPath, new_path: newPath }),
    }),

  deleteFile: (shareId: string, path: string, csrfToken: string, recursive: boolean) =>
    request<{ status: string }>(
      `/api/shares/${shareId}/files?path=${encodeURIComponent(path)}&confirm=1${recursive ? '&recursive=1' : ''}`,
      { method: 'DELETE', headers: { 'X-CSRF-Token': csrfToken } },
    ),

  // ---- 移动/复制(2026-12-16) ----
  // mode=move 且同共享 → 后端同步 os.Rename, 返回 {status:"moved"};
  // 复制/跨共享 → 202 返回 {status:"accepted", task}, 前端轮询 transferGet。
  transferStart: (body: {
    mode: 'copy' | 'move'
    src_share_id: string
    src_path: string
    dst_share_id: string
    dst_dir: string
  }, csrfToken: string) =>
    request<{ status: string; task?: TransferTask }>('/api/transfers', {
      method: 'POST',
      headers: { 'X-CSRF-Token': csrfToken },
      body: JSON.stringify(body),
    }),

  transferGet: (id: string) => request<TransferTask>(`/api/transfers/${encodeURIComponent(id)}`),

  transferList: () => request<{ tasks: TransferTask[] }>('/api/transfers'),

  // ---- 回收站(Soft Delete, 2026-12-12): 删除=移入共享盘 .trash/, 可恢复 ----
  trashList: () => request<{ items: TrashItem[] }>('/api/trash'),

  trashRestore: (id: string, csrfToken: string) =>
    request<{ status: string }>(`/api/trash/${encodeURIComponent(id)}/restore`, {
      method: 'POST',
      headers: { 'X-CSRF-Token': csrfToken },
    }),

  trashPurge: (id: string, csrfToken: string) =>
    request<{ status: string }>(`/api/trash/${encodeURIComponent(id)}`, {
      method: 'DELETE',
      headers: { 'X-CSRF-Token': csrfToken },
    }),

  csrf: () => request<{ token: string }>('/api/csrf'),

  // ---- 临时签名直链(本地播放器/M3U 用, 2026-12-11 新增) ----
  // 返回 { token, expires_at, url }: url 是带 token 的完整下载直链,
  // 交给本地播放器(PotPlayer/VLC)或写进 M3U 播放列表。
  // token 有效期 2h, 绑定 share_id+path, 过期需重新签发。
  streamToken: (shareId: string, path: string) =>
    request<{ token: string; expires_at: string; url: string }>(
      `/api/shares/${shareId}/stream-token?path=${encodeURIComponent(path)}`,
    ),

  // ---- 网页播放进度记忆/断点续播(2026-12-16) ----
  // GET 读进度(无记录返回 0/0); PUT 存进度(带 CSRF); DELETE 清进度。
  // 只服务网页 <video>/<audio> 播放; 本地播放 M3U / 下载不追踪。
  progressGet: (shareId: string, path: string) =>
    request<PlaybackProgress>(
      `/api/shares/${encodeURIComponent(shareId)}/progress?path=${encodeURIComponent(path)}`,
    ),

  progressPut: (shareId: string, body: { path: string; position_sec: number; duration_sec: number }, csrfToken: string) =>
    request<{ status: string }>(`/api/shares/${encodeURIComponent(shareId)}/progress`, {
      method: 'PUT',
      headers: { 'X-CSRF-Token': csrfToken },
      body: JSON.stringify(body),
    }),

  progressDelete: (shareId: string, path: string, csrfToken: string) =>
    request<{ status: string }>(
      `/api/shares/${encodeURIComponent(shareId)}/progress?path=${encodeURIComponent(path)}`,
      { method: 'DELETE', headers: { 'X-CSRF-Token': csrfToken } },
    ),

  audit: (limit = 100) => request<{ events: AuditEvent[] }>(`/api/audit?limit=${limit}`),

  // ---- 改密(默认密码强制修改 + 日常改密, 2026-12-11) ----
  changePassword: (oldPassword: string, newPassword: string, csrfToken: string) =>
    request<{ status: string }>('/api/auth/change-password', {
      method: 'POST',
      headers: { 'X-CSRF-Token': csrfToken },
      body: JSON.stringify({ old_password: oldPassword, new_password: newPassword }),
    }),

  // ---- RBAC 管理接口(admin only, 2026-12-11) ----
  adminListRoles: () => request<{ roles: RoleView[] }>('/api/admin/roles'),

  adminCreateRole: (name: string, displayName: string, description: string, csrfToken: string) =>
    request<RoleView>('/api/admin/roles', {
      method: 'POST',
      headers: { 'X-CSRF-Token': csrfToken },
      body: JSON.stringify({ name, display_name: displayName, description }),
    }),

  adminUpdateRole: (id: string, displayName: string, description: string, csrfToken: string) =>
    request<RoleView>(`/api/admin/roles/${id}`, {
      method: 'PUT',
      headers: { 'X-CSRF-Token': csrfToken },
      body: JSON.stringify({ display_name: displayName, description }),
    }),

  adminDeleteRole: (id: string, csrfToken: string) =>
    request<{ status: string }>(`/api/admin/roles/${id}`, {
      method: 'DELETE',
      headers: { 'X-CSRF-Token': csrfToken },
    }),

  adminSetRoleShares: (id: string, grants: RoleShareGrant[], csrfToken: string) =>
    request<{ status: string; count: number }>(`/api/admin/roles/${id}/shares`, {
      method: 'PUT',
      headers: { 'X-CSRF-Token': csrfToken },
      body: JSON.stringify({ grants }),
    }),

  adminListUsers: () => request<{ users: UserView[] }>('/api/admin/users'),

  adminCreateUser: (username: string, password: string, displayName: string, roleIds: string[], csrfToken: string) =>
    request<{ id: string; username: string }>('/api/admin/users', {
      method: 'POST',
      headers: { 'X-CSRF-Token': csrfToken },
      body: JSON.stringify({ username, password, display_name: displayName, role_ids: roleIds }),
    }),

  adminResetPassword: (id: string, password: string, csrfToken: string) =>
    request<{ status: string }>(`/api/admin/users/${id}/password`, {
      method: 'POST',
      headers: { 'X-CSRF-Token': csrfToken },
      body: JSON.stringify({ password }),
    }),

  adminAssignRole: (userId: string, roleId: string, csrfToken: string) =>
    request<{ status: string }>(`/api/admin/users/${userId}/roles`, {
      method: 'POST',
      headers: { 'X-CSRF-Token': csrfToken },
      body: JSON.stringify({ role_id: roleId }),
    }),

  adminUnassignRole: (userId: string, roleId: string, csrfToken: string) =>
    request<{ status: string }>(`/api/admin/users/${userId}/roles/${roleId}`, {
      method: 'DELETE',
      headers: { 'X-CSRF-Token': csrfToken },
    }),
}