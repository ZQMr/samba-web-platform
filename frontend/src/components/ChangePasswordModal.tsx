import { useState, FormEvent } from 'react'
import { api } from '../lib/api'
import { useAuth } from '../lib/auth'
import Modal from './Modal'

// ChangePasswordModal — 修改密码弹窗(2026-12-11 RBAC; 2026-12-16 换肤)。
// forced=true 时为"默认密码强制修改"模式: 走统一 Modal 的 dismissible=false
// — 无取消按钮、点遮罩不关、ESC 不关、无 ✕, 只能改密成功或点登出。
// 普通改密可取消(按钮+遮罩+ESC 三退路)。

export default function ChangePasswordModal({
  forced,
  onDone,
  onCancel,
}: {
  forced: boolean
  onDone: () => Promise<void> | void
  onCancel: () => void
}) {
  const [oldPwd, setOldPwd] = useState('')
  const [newPwd, setNewPwd] = useState('')
  const [confirmPwd, setConfirmPwd] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const { logout } = useAuth()

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setError('')
    if (newPwd.length < 8) {
      setError('新密码至少 8 位')
      return
    }
    if (newPwd !== confirmPwd) {
      setError('两次输入的新密码不一致')
      return
    }
    if (newPwd === oldPwd) {
      setError('新密码不能与旧密码相同')
      return
    }
    setBusy(true)
    try {
      const csrf = await api.csrf()
      await api.changePassword(oldPwd, newPwd, csrf.token)
      await onDone()
    } catch (err) {
      const e2 = err as { message?: string }
      setError(e2.message || '改密失败')
    } finally {
      setBusy(false)
    }
  }

  return (
    <Modal
      title={forced ? '首次登录 — 必须修改密码' : '修改密码'}
      onClose={onCancel}
      dismissible={!forced}
      size="sm"
    >
      {forced && (
        <p className="mb-3 text-sm text-warning">
          当前账号仍在使用初始密码，为了安全请先修改密码后再继续使用。
        </p>
      )}
      <form onSubmit={submit} className="space-y-3">
        <div>
          <label className="mb-1 block text-sm font-medium">旧密码</label>
          <input
            type="password"
            value={oldPwd}
            onChange={(e) => setOldPwd(e.target.value)}
            className="input input-bordered w-full"
            autoFocus
            required
          />
        </div>
        <div>
          <label className="mb-1 block text-sm font-medium">新密码(至少 8 位)</label>
          <input
            type="password"
            value={newPwd}
            onChange={(e) => setNewPwd(e.target.value)}
            className="input input-bordered w-full"
            required
          />
        </div>
        <div>
          <label className="mb-1 block text-sm font-medium">确认新密码</label>
          <input
            type="password"
            value={confirmPwd}
            onChange={(e) => setConfirmPwd(e.target.value)}
            className="input input-bordered w-full"
            required
          />
        </div>
        {error && <div className="alert alert-error text-sm"><span className="break-all">{error}</span></div>}
        <div className="flex justify-end gap-2 pt-1">
          {!forced && (
            <button
              type="button"
              onClick={onCancel}
              disabled={busy}
              className="btn btn-sm whitespace-nowrap"
            >
              取消
            </button>
          )}
          {forced && (
            <button
              type="button"
              onClick={logout}
              disabled={busy}
              className="btn btn-sm whitespace-nowrap"
            >
              登出
            </button>
          )}
          <button
            type="submit"
            disabled={busy}
            className="btn btn-primary btn-sm whitespace-nowrap"
          >
            {busy ? '提交中…' : '确认修改'}
          </button>
        </div>
      </form>
    </Modal>
  )
}
