import { useState, FormEvent } from 'react'
import { useNavigate } from 'react-router-dom'
import { api } from '../lib/api'
import { useAuth } from '../lib/auth'
import ThemeMenu from '../components/ThemeMenu'

// LoginPage — 登录页(2026-12-16 换肤): 品牌标题 + 柔和纯 CSS 渐变背景 +
// 居中卡片。登录流程不变: api.login → refresh() → 跳 /shares。

export default function LoginPage() {
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(false)
  const nav = useNavigate()
  const { refresh } = useAuth()

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setError('')
    setLoading(true)
    try {
      await api.login(username, password)
      await refresh()
      nav('/shares', { replace: true })
    } catch (err) {
      setError(err instanceof Error ? err.message : '登录失败')
    } finally {
      setLoading(false)
    }
  }

  return (
    <div className="login-bg flex min-h-screen items-center justify-center p-4">
      {/* 右上角主题切换(未登录也可换) */}
      <div className="absolute right-4 top-4">
        <ThemeMenu />
      </div>

      <div className="w-full max-w-sm">
        <div className="mb-6 text-center">
          <h1 className="text-2xl font-bold tracking-wide">Samba Web 平台</h1>
          <p className="mt-1 text-sm opacity-60">局域网文件共享 · 安全访问</p>
        </div>
        <form onSubmit={submit} className="card bg-base-100 p-6 shadow-xl md:p-8">
          <div className="space-y-4">
            <div>
              <label className="mb-1 block text-sm font-medium">用户名</label>
              <input
                type="text"
                value={username}
                onChange={(e) => setUsername(e.target.value)}
                className="input input-bordered w-full"
                autoFocus
                required
              />
            </div>
            <div>
              <label className="mb-1 block text-sm font-medium">密码</label>
              <input
                type="password"
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                className="input input-bordered w-full"
                required
              />
            </div>
            {error && (
              <div className="alert alert-error text-sm" role="alert">
                <span className="break-all">{error}</span>
              </div>
            )}
            <button
              type="submit"
              disabled={loading}
              className="btn btn-primary w-full"
            >
              {loading ? '登录中…' : '登录'}
            </button>
          </div>
        </form>
      </div>
    </div>
  )
}
