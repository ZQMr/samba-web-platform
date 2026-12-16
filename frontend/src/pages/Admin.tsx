import { useEffect, useState, FormEvent } from 'react'
import { Link } from 'react-router-dom'
import { api, RoleView, UserView, ShareView } from '../lib/api'
import AppHeader from '../components/AppHeader'
import Modal from '../components/Modal'

// AdminPage — 管理后台(2026-12-11 RBAC; 2026-12-16 换肤)。仅 admin 角色可见
// (App.tsx 路由守卫 + 后端 requireAdmin 双重强制; 这里隐藏入口只是 UX)。
// Tabs: 用户管理 / 角色管理。弹窗统一走 components/Modal(三退路)。
export default function AdminPage() {
  const [tab, setTab] = useState<'users' | 'roles'>('users')

  return (
    <div className="min-h-screen bg-base-100">
      <AppHeader
        title="管理后台"
        back={<Link to="/shares" className="btn btn-ghost btn-sm shrink-0 whitespace-nowrap text-primary hover:underline">← 返回共享列表</Link>}
        left={
          <nav className="flex gap-1">
            <button
              onClick={() => setTab('users')}
              className={`btn btn-sm whitespace-nowrap ${tab === 'users' ? 'btn-primary' : 'btn-ghost'}`}
            >
              用户管理
            </button>
            <button
              onClick={() => setTab('roles')}
              className={`btn btn-sm whitespace-nowrap ${tab === 'roles' ? 'btn-primary' : 'btn-ghost'}`}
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
      {error && <div className="alert alert-error mb-4 text-sm"><span className="break-all">{error}</span></div>}
      <div className="mb-4 flex flex-wrap items-center justify-between gap-2">
        <h2 className="text-lg font-semibold">用户列表</h2>
        <button onClick={() => setShowCreate(true)} className="btn btn-primary btn-sm shrink-0 whitespace-nowrap">
          + 新建用户
        </button>
      </div>

      {loading && (
        <div className="flex items-center gap-2 opacity-60">
          <span className="loading loading-spinner loading-sm"></span>
          加载中…
        </div>
      )}
      {!loading && (
        <div className="overflow-x-auto rounded-lg border border-base-200 bg-base-100 shadow-sm">
          <table className="table w-full min-w-[640px]">
            <thead>
              <tr>
                <th className="whitespace-nowrap text-sm">用户名</th>
                <th className="whitespace-nowrap text-sm">显示名</th>
                <th className="whitespace-nowrap text-sm">角色</th>
                <th className="whitespace-nowrap text-sm">状态</th>
                <th className="whitespace-nowrap text-right text-sm">操作</th>
              </tr>
            </thead>
            <tbody>
              {users.map((u) => (
                <tr key={u.id} className="hover:bg-base-200">
                  <td className="py-2 font-mono text-sm">{u.username}</td>
                  <td className="py-2 text-sm opacity-60">{u.display_name || '-'}</td>
                  <td className="py-2">
                    <div className="flex flex-wrap gap-1">
                      {u.roles.length === 0 && <span className="text-xs opacity-40">无角色</span>}
                      {u.roles.map((rn, i) => (
                        <span key={i} className="badge badge-primary badge-outline badge-sm whitespace-nowrap">{rn}</span>
                      ))}
                    </div>
                  </td>
                  <td className="py-2">
                    <span className={`badge badge-sm whitespace-nowrap ${u.status === 'active' ? 'badge-success badge-outline' : 'badge-ghost'}`}>
                      {u.status === 'active' ? '启用' : '禁用'}
                    </span>
                    {u.must_change_password ? (
                      <span className="badge badge-warning badge-outline badge-sm ml-1 whitespace-nowrap" title="首次登录需强制改密">待改密</span>
                    ) : null}
                  </td>
                  <td className="whitespace-nowrap py-2 text-right">
                    <div className="flex flex-nowrap justify-end gap-1">
                      <button onClick={() => setRoleTarget(u)} className="btn btn-xs whitespace-nowrap">分配角色</button>
                      <button onClick={() => setResetTarget(u)} className="btn btn-xs whitespace-nowrap">重置密码</button>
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
    <Modal title="新建用户" onClose={onClose} size="md">
      <form onSubmit={submit} className="space-y-3">
        <Field label="用户名" value={username} onChange={setUsername} required />
        <Field label="显示名(可选)" value={displayName} onChange={setDisplayName} />
        <Field label="初始密码(至少 8 位)" value={password} onChange={setPassword} type="password" required />
        <div>
          <label className="mb-1 block text-sm font-medium">分配角色</label>
          <div className="flex flex-wrap gap-2">
            {roles.map((r) => (
              <label key={r.id} className="flex items-center gap-1 rounded border border-base-200 px-2 py-1 text-sm">
                <input
                  type="checkbox"
                  className="checkbox checkbox-sm"
                  checked={roleIds.includes(r.id)}
                  onChange={(e) => setRoleIds(e.target.checked ? [...roleIds, r.id] : roleIds.filter((x) => x !== r.id))}
                />
                {r.display_name || r.name}
              </label>
            ))}
          </div>
        </div>
        {error && <div className="alert alert-error text-sm"><span className="break-all">{error}</span></div>}
        <div className="flex justify-end gap-2">
          <button type="button" onClick={onClose} className="btn btn-sm whitespace-nowrap">取消</button>
          <button type="submit" disabled={busy} className="btn btn-primary btn-sm whitespace-nowrap">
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
    <Modal title={`重置密码 — ${target.username}`} onClose={onClose} size="sm">
      <form onSubmit={submit} className="space-y-3">
        <p className="text-sm opacity-60">重置后该用户全部会话将被踢下线, 且"待改密"标记清除。</p>
        <Field label="新密码(至少 8 位)" value={password} onChange={setPassword} type="password" required />
        {error && <div className="alert alert-error text-sm"><span className="break-all">{error}</span></div>}
        <div className="flex justify-end gap-2">
          <button type="button" onClick={onClose} className="btn btn-sm whitespace-nowrap">取消</button>
          <button type="submit" disabled={busy} className="btn btn-primary btn-sm whitespace-nowrap">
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
    <Modal title={`分配角色 — ${target.username}`} onClose={onClose} size="md">
      <div className="space-y-2">
        {roles.map((r) => {
          const has = currentRoleIds.includes(r.id)
          return (
            <div key={r.id} className="flex items-center justify-between gap-2 rounded border border-base-200 px-3 py-2">
              <div className="min-w-0">
                <span className="break-all text-sm font-medium">{r.display_name || r.name}</span>
                <span className="ml-2 text-xs opacity-50">{r.name}{r.is_builtin ? ' · 内置' : ''}</span>
              </div>
              {has ? (
                <button onClick={() => onUnassign(target.id, r.id)} className="btn btn-xs shrink-0 whitespace-nowrap border-error bg-transparent text-error hover:bg-error/10">
                  移除
                </button>
              ) : (
                <button onClick={() => onAssign(target.id, r.id)} className="btn btn-primary btn-xs shrink-0 whitespace-nowrap">
                  添加
                </button>
              )}
            </div>
          )
        })}
      </div>
      <div className="mt-4 flex justify-end">
        <button onClick={onClose} className="btn btn-sm whitespace-nowrap">关闭</button>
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
      {error && <div className="alert alert-error mb-4 text-sm"><span className="break-all">{error}</span></div>}
      <div className="mb-4 flex flex-wrap items-center justify-between gap-2">
        <h2 className="text-lg font-semibold">角色列表</h2>
        <button onClick={() => setShowCreate(true)} className="btn btn-primary btn-sm shrink-0 whitespace-nowrap">
          + 新建角色
        </button>
      </div>

      {loading && (
        <div className="flex items-center gap-2 opacity-60">
          <span className="loading loading-spinner loading-sm"></span>
          加载中…
        </div>
      )}
      {!loading && (
        <div className="space-y-3">
          {roles.map((r) => (
            <div key={r.id} className="card border border-base-200 bg-base-100 p-4 shadow-sm">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="min-w-0">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="break-all font-medium">{r.display_name || r.name}</span>
                    <span className="badge badge-ghost badge-sm whitespace-nowrap">{r.name}</span>
                    {r.is_builtin && (
                      <span className="badge badge-warning badge-outline badge-sm whitespace-nowrap" title="内置保留角色: 不可删除/改名/降级">内置</span>
                    )}
                  </div>
                  {r.description && <div className="mt-1 break-all text-sm opacity-60">{r.description}</div>}
                </div>
                <div className="flex shrink-0 gap-1">
                  <button onClick={() => setEditTarget(r)} className="btn btn-xs whitespace-nowrap">授权共享盘</button>
                  {!r.is_builtin && (
                    <button onClick={() => doDelete(r)} className="btn btn-xs whitespace-nowrap border-error bg-transparent text-error hover:bg-error/10">删除</button>
                  )}
                </div>
              </div>
              {r.shares.length > 0 && (
                <div className="mt-2 flex flex-wrap gap-1">
                  {r.shares.map((s, i) => (
                    <span key={i} className="badge badge-primary badge-outline badge-sm whitespace-nowrap">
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
    <Modal title="新建角色" onClose={onClose} size="sm">
      <form onSubmit={submit} className="space-y-3">
        <Field label="角色标识(英文, 如 visitor/editor)" value={name} onChange={setName} required />
        <Field label="显示名(如: 只读访客)" value={displayName} onChange={setDisplayName} />
        <Field label="描述(可选)" value={description} onChange={setDescription} />
        {error && <div className="alert alert-error text-sm"><span className="break-all">{error}</span></div>}
        <div className="flex justify-end gap-2">
          <button type="button" onClick={onClose} className="btn btn-sm whitespace-nowrap">取消</button>
          <button type="submit" disabled={busy} className="btn btn-primary btn-sm whitespace-nowrap">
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
    <Modal title={`授权共享盘 — ${role.display_name || role.name}`} onClose={onClose} size="md">
      <p className="mb-3 text-sm opacity-60">勾选该角色可访问的共享盘与读写权限(保存为全量覆盖)。限制目录默认 / 表示整盘; 填如 /MUSIC 则用户只能看到并访问该目录及子树。</p>
      <div className="space-y-2">
        {allShareIds.map((id) => {
          const g = grants[id] || { can_read: false, can_write: false, allowed_path: '/' }
          const enabled = g.can_read || g.can_write
          return (
            <div key={id} className="rounded border border-base-200 px-3 py-2">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="text-sm">{shareName(id)} <span className="text-xs opacity-40">({id})</span></span>
                <div className="flex shrink-0 gap-3">
                  <label className="flex items-center gap-1 text-sm">
                    <input type="checkbox" className="checkbox checkbox-sm" checked={g.can_read} onChange={() => toggle(id, 'can_read')} />
                    读
                  </label>
                  <label className="flex items-center gap-1 text-sm">
                    <input type="checkbox" className="checkbox checkbox-sm" checked={g.can_write} onChange={() => toggle(id, 'can_write')} disabled={!g.can_read && !g.can_write} />
                    写
                  </label>
                </div>
              </div>
              {enabled && (
                <div className="mt-2 flex items-center gap-2">
                  <label className="whitespace-nowrap text-xs opacity-60">限制目录</label>
                  <input
                    type="text"
                    value={g.allowed_path}
                    onChange={(e) => setPath(id, e.target.value)}
                    placeholder="/ (整盘)"
                    className="input input-bordered input-sm w-full min-w-0"
                  />
                </div>
              )}
            </div>
          )
        })}
      </div>
      {error && <div className="alert alert-error mt-3 text-sm"><span className="break-all">{error}</span></div>}
      <div className="mt-4 flex justify-end gap-2">
        <button onClick={onClose} className="btn btn-sm whitespace-nowrap">取消</button>
        <button onClick={save} disabled={busy} className="btn btn-primary btn-sm whitespace-nowrap">
          {busy ? '保存中…' : '保存授权'}
        </button>
      </div>
    </Modal>
  )
}

// ---------- 通用小组件 ----------
// (2026-12-16 换肤: 原文件内私有 Modal 已删除 — 全站统一走
//  components/Modal.tsx, 三退路: 按钮+遮罩+ESC, max-h 内滚。)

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
        className="input input-bordered w-full"
        required={required}
      />
    </div>
  )
}