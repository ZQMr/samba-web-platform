import { useEffect, useState, FormEvent } from 'react'
import { Link } from 'react-router-dom'
import { api, RoleView, UserView, ShareView } from '../lib/api'
import AppHeader from '../components/AppHeader'

// AdminPage — 管理后台(2026-12-11 RBAC)。仅 admin 角色可见(App.tsx 路由守卫
// + 后端 requireAdmin 双重强制; 这里隐藏入口只是 UX)。
// Tabs: 用户管理 / 角色管理。
export default function AdminPage() {
  const [tab, setTab] = useState<'users' | 'roles'>('users')

  return (
    <div className="min-h-screen bg-gray-50">
      <AppHeader
        title="管理后台"
        back={<Link to="/shares" className="shrink-0 whitespace-nowrap text-sm text-blue-600 hover:underline">← 返回共享列表</Link>}
        left={
          <nav className="flex gap-1">
            <button
              onClick={() => setTab('users')}
              className={`whitespace-nowrap rounded px-3 py-1.5 text-sm ${tab === 'users' ? 'bg-blue-600 text-white' : 'hover:bg-gray-100'}`}
            >
              用户管理
            </button>
            <button
              onClick={() => setTab('roles')}
              className={`whitespace-nowrap rounded px-3 py-1.5 text-sm ${tab === 'roles' ? 'bg-blue-600 text-white' : 'hover:bg-gray-100'}`}
            >
              角色管理
            </button>
          </nav>
        }
      />

      <main className="mx-auto max-w-6xl p-4 md:p-6">
        {tab === 'users' ? <UsersTab /> : <RolesTab />}
      </main>
    </div>
  )
}

// ---------- 用户管理 Tab ----------

function UsersTab() {
  const [users, setUsers] = useState<UserView[]>([])
  const [roles, setRoles] = useState<RoleView[]>([])
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(true)
  const [showCreate, setShowCreate] = useState(false)
  const [resetTarget, setResetTarget] = useState<UserView | null>(null)
  const [roleTarget, setRoleTarget] = useState<UserView | null>(null)

  const reload = () => {
    setLoading(true)
    Promise.all([api.adminListUsers(), api.adminListRoles()])
      .then(([u, r]) => { setUsers(u.users); setRoles(r.roles) })
      .catch((e) => setError(e.message))
      .finally(() => setLoading(false))
  }
  useEffect(reload, [])

  const doAssign = async (userId: string, roleId: string) => {
    try {
      const csrf = await api.csrf()
      await api.adminAssignRole(userId, roleId, csrf.token)
      setRoleTarget(null)
      reload()
    } catch (e) { setError((e as Error).message) }
  }

  const doUnassign = async (userId: string, roleId: string) => {
    if (!confirm('确认移除该用户的此角色?')) return
    try {
      const csrf = await api.csrf()
      await api.adminUnassignRole(userId, roleId, csrf.token)
      reload()
    } catch (e) { setError((e as Error).message) }
  }

  return (
    <div>
      {error && <div className="mb-4 rounded bg-red-50 px-4 py-3 text-red-600">{error}</div>}
      <div className="mb-4 flex flex-wrap items-center justify-between gap-2">
        <h2 className="text-lg font-semibold">用户列表</h2>
        <button onClick={() => setShowCreate(true)} className="shrink-0 whitespace-nowrap rounded bg-blue-600 px-3 py-1.5 text-sm text-white hover:bg-blue-700">
          + 新建用户
        </button>
      </div>

      {loading && <div className="text-gray-500">加载中…</div>}
      {!loading && (
        <div className="overflow-x-auto rounded-lg bg-white shadow-sm">
          <table className="w-full min-w-[640px]">
            <thead className="bg-gray-50">
              <tr>
                <th className="whitespace-nowrap px-4 py-3 text-left text-sm font-medium text-gray-700">用户名</th>
                <th className="whitespace-nowrap px-4 py-3 text-left text-sm font-medium text-gray-700">显示名</th>
                <th className="whitespace-nowrap px-4 py-3 text-left text-sm font-medium text-gray-700">角色</th>
                <th className="whitespace-nowrap px-4 py-3 text-left text-sm font-medium text-gray-700">状态</th>
                <th className="whitespace-nowrap px-4 py-3 text-right text-sm font-medium text-gray-700">操作</th>
              </tr>
            </thead>
            <tbody className="divide-y">
              {users.map((u) => (
                <tr key={u.id} className="hover:bg-gray-50">
                  <td className="px-4 py-3 font-mono text-sm">{u.username}</td>
                  <td className="px-4 py-3 text-sm text-gray-600">{u.display_name || '-'}</td>
                  <td className="px-4 py-3">
                    <div className="flex flex-wrap gap-1">
                      {u.roles.length === 0 && <span className="text-xs text-gray-400">无角色</span>}
                      {u.roles.map((rn, i) => (
                        <span key={i} className="rounded bg-indigo-100 px-2 py-0.5 text-xs text-indigo-700">{rn}</span>
                      ))}
                    </div>
                  </td>
                  <td className="px-4 py-3">
                    <span className={`rounded px-2 py-0.5 text-xs ${u.status === 'active' ? 'bg-green-100 text-green-700' : 'bg-gray-100 text-gray-600'}`}>
                      {u.status === 'active' ? '启用' : '禁用'}
                    </span>
                    {u.must_change_password ? (
                      <span className="ml-1 rounded bg-amber-100 px-2 py-0.5 text-xs text-amber-700" title="首次登录需强制改密">待改密</span>
                    ) : null}
                  </td>
                  <td className="whitespace-nowrap px-4 py-3 text-right">
                    <div className="flex flex-nowrap justify-end gap-1">
                      <button onClick={() => setRoleTarget(u)} className="whitespace-nowrap rounded border px-2 py-1 text-xs hover:bg-gray-100">分配角色</button>
                      <button onClick={() => setResetTarget(u)} className="whitespace-nowrap rounded border px-2 py-1 text-xs hover:bg-gray-100">重置密码</button>
                    </div>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      {showCreate && <CreateUserModal roles={roles} onClose={() => setShowCreate(false)} onDone={() => { setShowCreate(false); reload() }} />}
      {resetTarget && <ResetPasswordModal target={resetTarget} onClose={() => setResetTarget(null)} onDone={() => { setResetTarget(null); reload() }} />}
      {roleTarget && (
        <RoleAssignModal
          target={roleTarget}
          roles={roles}
          onClose={() => setRoleTarget(null)}
          onAssign={doAssign}
          onUnassign={doUnassign}
        />
      )}
    </div>
  )
}

function CreateUserModal({ roles, onClose, onDone }: { roles: RoleView[]; onClose: () => void; onDone: () => void }) {
  const [username, setUsername] = useState('')
  const [displayName, setDisplayName] = useState('')
  const [password, setPassword] = useState('')
  const [roleIds, setRoleIds] = useState<string[]>([])
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setError('')
    if (password.length < 8) { setError('密码至少 8 位'); return }
    setBusy(true)
    try {
      const csrf = await api.csrf()
      await api.adminCreateUser(username, password, displayName, roleIds, csrf.token)
      onDone()
    } catch (err) { setError((err as Error).message) }
    finally { setBusy(false) }
  }

  return (
    <Modal title="新建用户" onClose={onClose}>
      <form onSubmit={submit} className="space-y-3">
        <Field label="用户名" value={username} onChange={setUsername} required />
        <Field label="显示名(可选)" value={displayName} onChange={setDisplayName} />
        <Field label="初始密码(至少 8 位)" value={password} onChange={setPassword} type="password" required />
        <div>
          <label className="mb-1 block text-sm font-medium">分配角色</label>
          <div className="flex flex-wrap gap-2">
            {roles.map((r) => (
              <label key={r.id} className="flex items-center gap-1 rounded border px-2 py-1 text-sm">
                <input
                  type="checkbox"
                  checked={roleIds.includes(r.id)}
                  onChange={(e) => setRoleIds(e.target.checked ? [...roleIds, r.id] : roleIds.filter((x) => x !== r.id))}
                />
                {r.display_name || r.name}
              </label>
            ))}
          </div>
        </div>
        {error && <div className="rounded bg-red-50 px-3 py-2 text-sm text-red-600">{error}</div>}
        <div className="flex justify-end gap-2">
          <button type="button" onClick={onClose} className="rounded border px-4 py-1.5 text-sm hover:bg-gray-100">取消</button>
          <button type="submit" disabled={busy} className="rounded bg-blue-600 px-4 py-1.5 text-sm text-white hover:bg-blue-700 disabled:opacity-50">
            {busy ? '创建中…' : '创建'}
          </button>
        </div>
      </form>
    </Modal>
  )
}

function ResetPasswordModal({ target, onClose, onDone }: { target: UserView; onClose: () => void; onDone: () => void }) {
  const [password, setPassword] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setError('')
    if (password.length < 8) { setError('密码至少 8 位'); return }
    setBusy(true)
    try {
      const csrf = await api.csrf()
      await api.adminResetPassword(target.id, password, csrf.token)
      onDone()
    } catch (err) { setError((err as Error).message) }
    finally { setBusy(false) }
  }

  return (
    <Modal title={`重置密码 — ${target.username}`} onClose={onClose}>
      <form onSubmit={submit} className="space-y-3">
        <p className="text-sm text-gray-600">重置后该用户全部会话将被踢下线, 且"待改密"标记清除。</p>
        <Field label="新密码(至少 8 位)" value={password} onChange={setPassword} type="password" required />
        {error && <div className="rounded bg-red-50 px-3 py-2 text-sm text-red-600">{error}</div>}
        <div className="flex justify-end gap-2">
          <button type="button" onClick={onClose} className="rounded border px-4 py-1.5 text-sm hover:bg-gray-100">取消</button>
          <button type="submit" disabled={busy} className="rounded bg-blue-600 px-4 py-1.5 text-sm text-white hover:bg-blue-700 disabled:opacity-50">
            {busy ? '提交中…' : '确认重置'}
          </button>
        </div>
      </form>
    </Modal>
  )
}

function RoleAssignModal({
  target, roles, onClose, onAssign, onUnassign,
}: {
  target: UserView
  roles: RoleView[]
  onClose: () => void
  onAssign: (userId: string, roleId: string) => void
  onUnassign: (userId: string, roleId: string) => void
}) {
  // 当前用户已有角色(按显示名匹配回 role id)
  const currentRoleIds = roles.filter((r) => target.roles.includes(r.display_name || r.name)).map((r) => r.id)
  return (
    <Modal title={`分配角色 — ${target.username}`} onClose={onClose}>
      <div className="space-y-2">
        {roles.map((r) => {
          const has = currentRoleIds.includes(r.id)
          return (
            <div key={r.id} className="flex items-center justify-between rounded border px-3 py-2">
              <div>
                <span className="text-sm font-medium">{r.display_name || r.name}</span>
                <span className="ml-2 text-xs text-gray-500">{r.name}{r.is_builtin ? ' · 内置' : ''}</span>
              </div>
              {has ? (
                <button onClick={() => onUnassign(target.id, r.id)} className="rounded border border-red-300 px-2 py-1 text-xs text-red-600 hover:bg-red-50">
                  移除
                </button>
              ) : (
                <button onClick={() => onAssign(target.id, r.id)} className="rounded bg-blue-600 px-2 py-1 text-xs text-white hover:bg-blue-700">
                  添加
                </button>
              )}
            </div>
          )
        })}
      </div>
      <div className="mt-4 flex justify-end">
        <button onClick={onClose} className="rounded border px-4 py-1.5 text-sm hover:bg-gray-100">关闭</button>
      </div>
    </Modal>
  )
}

// ---------- 角色管理 Tab ----------

function RolesTab() {
  const [roles, setRoles] = useState<RoleView[]>([])
  const [shares, setShares] = useState<ShareView[]>([])
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(true)
  const [showCreate, setShowCreate] = useState(false)
  const [editTarget, setEditTarget] = useState<RoleView | null>(null)

  const reload = () => {
    setLoading(true)
    Promise.all([api.adminListRoles(), api.shares()])
      .then(([r, s]) => { setRoles(r.roles); setShares(s.shares) })
      .catch((e) => setError(e.message))
      .finally(() => setLoading(false))
  }
  useEffect(reload, [])

  const doDelete = async (role: RoleView) => {
    if (!confirm(`确认删除角色「${role.display_name || role.name}」? 该角色的共享授权与用户绑定将一并清除。`)) return
    try {
      const csrf = await api.csrf()
      await api.adminDeleteRole(role.id, csrf.token)
      reload()
    } catch (e) { setError((e as Error).message) }
  }

  return (
    <div>
      {error && <div className="mb-4 rounded bg-red-50 px-4 py-3 text-red-600">{error}</div>}
      <div className="mb-4 flex flex-wrap items-center justify-between gap-2">
        <h2 className="text-lg font-semibold">角色列表</h2>
        <button onClick={() => setShowCreate(true)} className="shrink-0 whitespace-nowrap rounded bg-blue-600 px-3 py-1.5 text-sm text-white hover:bg-blue-700">
          + 新建角色
        </button>
      </div>

      {loading && <div className="text-gray-500">加载中…</div>}
      {!loading && (
        <div className="space-y-3">
          {roles.map((r) => (
            <div key={r.id} className="rounded-lg bg-white p-4 shadow-sm">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="min-w-0">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="break-all font-medium">{r.display_name || r.name}</span>
                    <span className="whitespace-nowrap rounded bg-gray-100 px-2 py-0.5 text-xs text-gray-600">{r.name}</span>
                    {r.is_builtin && (
                      <span className="whitespace-nowrap rounded bg-amber-100 px-2 py-0.5 text-xs text-amber-700" title="内置保留角色: 不可删除/改名/降级">内置</span>
                    )}
                  </div>
                  {r.description && <div className="mt-1 break-all text-sm text-gray-500">{r.description}</div>}
                </div>
                <div className="flex shrink-0 gap-1">
                  <button onClick={() => setEditTarget(r)} className="whitespace-nowrap rounded border px-2 py-1 text-xs hover:bg-gray-100">授权共享盘</button>
                  {!r.is_builtin && (
                    <button onClick={() => doDelete(r)} className="whitespace-nowrap rounded border border-red-300 px-2 py-1 text-xs text-red-600 hover:bg-red-50">删除</button>
                  )}
                </div>
              </div>
              {r.shares.length > 0 && (
                <div className="mt-2 flex flex-wrap gap-1">
                  {r.shares.map((s, i) => (
                    <span key={i} className="rounded bg-blue-50 px-2 py-0.5 text-xs text-blue-700">
                      {s.share_id}{s.can_write ? ' · 读写' : s.can_read ? ' · 只读' : ''}{s.allowed_path && s.allowed_path !== '/' ? ` · 限 ${s.allowed_path}` : ''}
                    </span>
                  ))}
                </div>
              )}
            </div>
          ))}
        </div>
      )}

      {showCreate && <CreateRoleModal onClose={() => setShowCreate(false)} onDone={() => { setShowCreate(false); reload() }} />}
      {editTarget && <RoleSharesModal role={editTarget} shares={shares} onClose={() => setEditTarget(null)} onDone={() => { setEditTarget(null); reload() }} />}
    </div>
  )
}

function CreateRoleModal({ onClose, onDone }: { onClose: () => void; onDone: () => void }) {
  const [name, setName] = useState('')
  const [displayName, setDisplayName] = useState('')
  const [description, setDescription] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setError('')
    setBusy(true)
    try {
      const csrf = await api.csrf()
      await api.adminCreateRole(name, displayName, description, csrf.token)
      onDone()
    } catch (err) { setError((err as Error).message) }
    finally { setBusy(false) }
  }

  return (
    <Modal title="新建角色" onClose={onClose}>
      <form onSubmit={submit} className="space-y-3">
        <Field label="角色标识(英文, 如 visitor/editor)" value={name} onChange={setName} required />
        <Field label="显示名(如: 只读访客)" value={displayName} onChange={setDisplayName} />
        <Field label="描述(可选)" value={description} onChange={setDescription} />
        {error && <div className="rounded bg-red-50 px-3 py-2 text-sm text-red-600">{error}</div>}
        <div className="flex justify-end gap-2">
          <button type="button" onClick={onClose} className="rounded border px-4 py-1.5 text-sm hover:bg-gray-100">取消</button>
          <button type="submit" disabled={busy} className="rounded bg-blue-600 px-4 py-1.5 text-sm text-white hover:bg-blue-700 disabled:opacity-50">
            {busy ? '创建中…' : '创建'}
          </button>
        </div>
      </form>
    </Modal>
  )
}

// RoleSharesModal — 勾选角色可访问的共享盘及读写权限(全量覆盖保存)。
// 目录级 ACL(2026-12-11): 每个共享旁可填"限制目录"(默认 / = 整盘),
// 如 /MUSIC 表示该角色只能看到这个目录及子树, 盘内其他目录不可见不可达。
function RoleSharesModal({ role, shares, onClose, onDone }: {
  role: RoleView
  shares: ShareView[]
  onClose: () => void
  onDone: () => void
}) {
  // 初始状态: 已有授权预填; share_id 不在当前共享列表里的(已下线)也保留展示
  const [grants, setGrants] = useState<Record<string, { can_read: boolean; can_write: boolean; allowed_path: string }>>(() => {
    const init: Record<string, { can_read: boolean; can_write: boolean; allowed_path: string }> = {}
    for (const s of role.shares) init[s.share_id] = { can_read: s.can_read, can_write: s.can_write, allowed_path: s.allowed_path || '/' }
    return init
  })
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  // 全部共享 ID(含已授权但可能离线/下线的)
  const allShareIds = Array.from(new Set([...shares.map((s) => s.share_id), ...Object.keys(grants)]))
  const shareName = (id: string) => shares.find((s) => s.share_id === id)?.name || id

  const toggle = (shareId: string, field: 'can_read' | 'can_write') => {
    setGrants((g) => {
      const cur = g[shareId] || { can_read: false, can_write: false, allowed_path: '/' }
      const next = { ...cur, [field]: !cur[field] }
      // 写权限蕴含读权限(UI 层同步, 后端也会兜底抬升)
      if (field === 'can_write' && next.can_write) next.can_read = true
      // 取消读权限时连带清写(无读必无写)
      if (field === 'can_read' && !next.can_read) next.can_write = false
      return { ...g, [shareId]: next }
    })
  }

  const setPath = (shareId: string, v: string) => {
    setGrants((g) => {
      const cur = g[shareId] || { can_read: false, can_write: false, allowed_path: '/' }
      return { ...g, [shareId]: { ...cur, allowed_path: v } }
    })
  }

  const save = async () => {
    setError('')
    setBusy(true)
    try {
      const csrf = await api.csrf()
      const payload = Object.entries(grants)
        .filter(([, v]) => v.can_read || v.can_write)
        .map(([shareId, v]) => ({
          share_id: shareId,
          can_read: v.can_read,
          can_write: v.can_write,
          // 空/纯空白 → "/"(整盘); 后端也会归一化, 这里先兜一层
          allowed_path: (v.allowed_path || '').trim() || '/',
        }))
      await api.adminSetRoleShares(role.id, payload, csrf.token)
      onDone()
    } catch (err) { setError((err as Error).message) }
    finally { setBusy(false) }
  }

  return (
    <Modal title={`授权共享盘 — ${role.display_name || role.name}`} onClose={onClose}>
      <p className="mb-3 text-sm text-gray-600">勾选该角色可访问的共享盘与读写权限(保存为全量覆盖)。限制目录默认 / 表示整盘; 填如 /MUSIC 则用户只能看到并访问该目录及子树。</p>
      <div className="space-y-2">
        {allShareIds.map((id) => {
          const g = grants[id] || { can_read: false, can_write: false, allowed_path: '/' }
          const enabled = g.can_read || g.can_write
          return (
            <div key={id} className="rounded border px-3 py-2">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="text-sm">{shareName(id)} <span className="text-xs text-gray-400">({id})</span></span>
                <div className="flex shrink-0 gap-3">
                  <label className="flex items-center gap-1 text-sm">
                    <input type="checkbox" checked={g.can_read} onChange={() => toggle(id, 'can_read')} />
                    读
                  </label>
                  <label className="flex items-center gap-1 text-sm">
                    <input type="checkbox" checked={g.can_write} onChange={() => toggle(id, 'can_write')} disabled={!g.can_read && !g.can_write} />
                    写
                  </label>
                </div>
              </div>
              {enabled && (
                <div className="mt-2 flex items-center gap-2">
                  <label className="text-xs text-gray-500 whitespace-nowrap">限制目录</label>
                  <input
                    type="text"
                    value={g.allowed_path}
                    onChange={(e) => setPath(id, e.target.value)}
                    placeholder="/ (整盘)"
                    className="w-full rounded border px-2 py-1 text-sm focus:border-blue-500 focus:outline-none"
                  />
                </div>
              )}
            </div>
          )
        })}
      </div>
      {error && <div className="mt-3 rounded bg-red-50 px-3 py-2 text-sm text-red-600">{error}</div>}
      <div className="mt-4 flex justify-end gap-2">
        <button onClick={onClose} className="rounded border px-4 py-1.5 text-sm hover:bg-gray-100">取消</button>
        <button onClick={save} disabled={busy} className="rounded bg-blue-600 px-4 py-1.5 text-sm text-white hover:bg-blue-700 disabled:opacity-50">
          {busy ? '保存中…' : '保存授权'}
        </button>
      </div>
    </Modal>
  )
}

// ---------- 通用小组件 ----------

function Modal({ title, onClose, children }: { title: string; onClose: () => void; children: React.ReactNode }) {
  // 移动端改造(2026-12-16 review 修复): onClose 之前声明了但没接线 —
  // 点遮罩/按 ESC 都关不掉弹窗。现在补上: 遮罩点击关闭 + ESC 关闭。
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [onClose])

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black bg-opacity-40 p-4"
      onClick={onClose}
    >
      <div
        className="max-h-[85vh] w-full max-w-md overflow-y-auto rounded-lg bg-white p-6 shadow-xl"
        onClick={(e) => e.stopPropagation()}
      >
        <h3 className="mb-4 text-lg font-bold">{title}</h3>
        {children}
      </div>
    </div>
  )
}

function Field({ label, value, onChange, type = 'text', required }: {
  label: string; value: string; onChange: (v: string) => void; type?: string; required?: boolean
}) {
  return (
    <div>
      <label className="mb-1 block text-sm font-medium">{label}</label>
      <input
        type={type}
        value={value}
        onChange={(e) => onChange(e.target.value)}
        className="w-full rounded border px-3 py-2 focus:border-blue-500 focus:outline-none"
        required={required}
      />
    </div>
  )
}