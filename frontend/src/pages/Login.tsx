import { useState, FormEvent } from 'react'
import { useNavigate } from 'react-router-dom'
import { api } from '../lib/api'
import { useAuth } from '../lib/auth'
import ThemeMenu from '../components/ThemeMenu'
import Icon from '../components/icons'

// LoginPage — 登录页(2026-12-19 分屏重做):
// 桌面端(md+) = 左品牌展示区(55%, 极光+细网格+节点装饰) + 右玻璃拟态登录卡(45%);
// 移动端(<md) = 单列堆叠: 紧凑品牌头 + 居中卡片, 大装饰隐藏。
// 视觉全部纯 CSS + 内联 SVG(见 index.css .login-* 类), 无外部图片、无新依赖。
// 登录流程完全不变: api.login → refresh() → 跳 /shares; 错误展示保留后端原文;
// 主题切换仍在右上角(ThemeMenu, 四主题+跟随系统)。

// ---- 登录表单本地图标(Feather 风 24x24 stroke; 不进共享 icons.tsx, 对其他页面零影响) ----

function IconUser({ className }: { className?: string }) {
  return (
    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" className={className} aria-hidden="true">
      <path d="M20 21v-2a4 4 0 0 0-4-4H8a4 4 0 0 0-4 4v2" />
      <circle cx="12" cy="7" r="4" />
    </svg>
  )
}

function IconLock({ className }: { className?: string }) {
  return (
    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" className={className} aria-hidden="true">
      <rect x="3" y="11" width="18" height="11" rx="2" ry="2" />
      <path d="M7 11V7a5 5 0 0 1 10 0v4" />
    </svg>
  )
}

function IconEye({ className }: { className?: string }) {
  return (
    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" className={className} aria-hidden="true">
      <path d="M1 12s4-8 11-8 11 8 11 8-4 8-11 8-11-8-11-8z" />
      <circle cx="12" cy="12" r="3" />
    </svg>
  )
}

function IconEyeOff({ className }: { className?: string }) {
  return (
    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" className={className} aria-hidden="true">
      <path d="M17.94 17.94A10.07 10.07 0 0 1 12 20c-7 0-11-8-11-8a18.45 18.45 0 0 1 5.06-5.94M9.9 4.24A9.12 9.12 0 0 1 12 4c7 0 11 8 11 8a18.5 18.5 0 0 1-2.16 3.19m-6.72-1.07a3 3 0 1 1-4.24-4.24" />
      <path d="M1 1l22 22" />
    </svg>
  )
}

function IconAlertCircle({ className }: { className?: string }) {
  return (
    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" className={className} aria-hidden="true">
      <circle cx="12" cy="12" r="10" />
      <path d="M12 8v4M12 16h.01" />
    </svg>
  )
}

// 左侧低调装饰: 服务器堆栈 + 轨道环 + 互联节点(私有云/NAS 意象), 低透明度不喧宾夺主
function BrandArt({ className }: { className?: string }) {
  return (
    <svg viewBox="0 0 420 160" fill="none" className={className} aria-hidden="true">
      <ellipse cx="210" cy="80" rx="192" ry="60" stroke="currentColor" strokeOpacity="0.12" strokeDasharray="3 7" />
      <ellipse cx="210" cy="80" rx="132" ry="40" stroke="currentColor" strokeOpacity="0.16" />
      <rect x="182" y="50" width="56" height="16" rx="4" stroke="currentColor" strokeOpacity="0.45" />
      <rect x="182" y="72" width="56" height="16" rx="4" stroke="currentColor" strokeOpacity="0.45" />
      <rect x="182" y="94" width="56" height="16" rx="4" stroke="currentColor" strokeOpacity="0.45" />
      <circle cx="191" cy="58" r="1.8" fill="currentColor" fillOpacity="0.55" />
      <circle cx="191" cy="80" r="1.8" fill="currentColor" fillOpacity="0.55" />
      <circle cx="191" cy="102" r="1.8" fill="currentColor" fillOpacity="0.55" />
      <path d="M238 58 L302 36" stroke="currentColor" strokeOpacity="0.22" />
      <path d="M238 80 L320 80" stroke="currentColor" strokeOpacity="0.22" />
      <path d="M238 102 L302 124" stroke="currentColor" strokeOpacity="0.22" />
      <path d="M182 58 L118 36" stroke="currentColor" strokeOpacity="0.22" />
      <path d="M182 80 L100 80" stroke="currentColor" strokeOpacity="0.22" />
      <path d="M182 102 L118 124" stroke="currentColor" strokeOpacity="0.22" />
      <circle cx="302" cy="36" r="4" fill="currentColor" fillOpacity="0.35" />
      <circle cx="320" cy="80" r="4" fill="currentColor" fillOpacity="0.35" />
      <circle cx="302" cy="124" r="4" fill="currentColor" fillOpacity="0.35" />
      <circle cx="118" cy="36" r="4" fill="currentColor" fillOpacity="0.35" />
      <circle cx="100" cy="80" r="4" fill="currentColor" fillOpacity="0.35" />
      <circle cx="118" cy="124" r="4" fill="currentColor" fillOpacity="0.35" />
    </svg>
  )
}

// 特性徽章(图标复用共享 icons.tsx: server/download/shield/play)
const FEATURES: { icon: 'server' | 'download' | 'shield' | 'play'; label: string }[] = [
  { icon: 'server', label: '私有部署' },
  { icon: 'download', label: '分片续传' },
  { icon: 'shield', label: '多角色权限' },
  { icon: 'play', label: '多端播放' },
]

export default function LoginPage() {
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [showPwd, setShowPwd] = useState(false)
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(false)
  const nav = useNavigate()
  const { refresh } = useAuth()

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (loading) return // 提交期间防重复(与按钮 disabled 双保险)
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
    <div className="login-shell flex min-h-screen flex-col md:flex-row">
      {/* 右上角主题切换(未登录也可换) */}
      <div className="absolute right-4 top-4 z-20">
        <ThemeMenu />
      </div>

      {/* ===== 左侧品牌展示区(md+ 55%) ===== */}
      <section className="relative hidden overflow-hidden md:flex md:w-[55%] md:shrink-0 md:flex-col md:justify-center md:px-12 lg:px-16 xl:px-20">
        <div className="login-aurora absolute inset-0" aria-hidden="true" />
        <div className="login-grid absolute inset-0" aria-hidden="true" />
        <div className="login-glow pointer-events-none absolute -inset-1/4" aria-hidden="true" />
        <div className="relative z-10 w-full max-w-xl">
          <div className="flex items-center gap-4">
            <div className="login-logo-mark flex h-14 w-14 shrink-0 items-center justify-center rounded-2xl text-white shadow-lg">
              <Icon name="server" className="h-7 w-7" />
            </div>
            <div className="min-w-0">
              <h1 className="text-3xl font-bold tracking-wide lg:text-4xl">Samba Web 平台</h1>
              <p className="mt-1 text-sm opacity-70">私有化文件与媒体中心</p>
            </div>
          </div>
          <p className="mt-6 max-w-md text-sm leading-relaxed opacity-60">
            把局域网里的 Samba/NAS 共享变成带权限管理的 Web 文件平台——浏览器里浏览、上传、下载、直接播放。
          </p>
          <div className="mt-8 flex flex-wrap gap-2.5">
            {FEATURES.map((f) => (
              <span key={f.label} className="login-pill">
                <Icon name={f.icon} className="h-3.5 w-3.5 shrink-0" />
                <span className="whitespace-nowrap">{f.label}</span>
              </span>
            ))}
          </div>
          <BrandArt className="mt-12 h-32 w-full max-w-md text-primary opacity-80" />
          <p className="mt-10 text-xs opacity-40">数据留在你自己的服务器上 · 局域网私有部署</p>
        </div>
      </section>

      {/* ===== 右侧登录区(md+ 45%) ===== */}
      <section className="relative flex flex-1 items-center justify-center p-4 md:p-8">
        <div className="login-card-glow pointer-events-none absolute left-1/2 top-1/2 hidden h-[420px] w-[420px] -translate-x-1/2 -translate-y-1/2 rounded-full md:block" aria-hidden="true" />
        <div className="relative w-full max-w-md">
          {/* 移动端紧凑品牌头(<md 可见) */}
          <div className="mb-6 text-center md:hidden">
            <div className="login-logo-mark mx-auto mb-3 flex h-12 w-12 items-center justify-center rounded-xl text-white shadow-md">
              <Icon name="server" className="h-6 w-6" />
            </div>
            <h1 className="text-xl font-bold tracking-wide">Samba Web 平台</h1>
            <p className="mt-1 text-xs opacity-60">私有化文件与媒体中心</p>
          </div>

          {/* 玻璃拟态登录卡片 */}
          <div className="login-glass rounded-2xl p-6 md:p-8">
            <form onSubmit={submit} className="space-y-4">
              <div>
                <label htmlFor="login-username" className="mb-1.5 block text-sm font-medium">用户名</label>
                <div className="relative">
                  <span className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 opacity-50">
                    <IconUser className="h-4 w-4" />
                  </span>
                  <input
                    id="login-username"
                    type="text"
                    value={username}
                    onChange={(e) => setUsername(e.target.value)}
                    className="login-input has-icon-left"
                    autoComplete="username"
                    autoFocus
                    required
                  />
                </div>
              </div>
              <div>
                <label htmlFor="login-password" className="mb-1.5 block text-sm font-medium">密码</label>
                <div className="relative">
                  <span className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 opacity-50">
                    <IconLock className="h-4 w-4" />
                  </span>
                  <input
                    id="login-password"
                    type={showPwd ? 'text' : 'password'}
                    value={password}
                    onChange={(e) => setPassword(e.target.value)}
                    className="login-input has-icon-left has-icon-right"
                    autoComplete="current-password"
                    required
                  />
                  <button
                    type="button"
                    onClick={() => setShowPwd((v) => !v)}
                    className="login-icon-btn absolute right-2 top-1/2 -translate-y-1/2 rounded-md p-1.5 opacity-60 transition-opacity hover:opacity-100"
                    aria-label={showPwd ? '隐藏密码' : '显示密码'}
                    title={showPwd ? '隐藏密码' : '显示密码'}
                  >
                    {showPwd ? <IconEyeOff className="h-4 w-4" /> : <IconEye className="h-4 w-4" />}
                  </button>
                </div>
              </div>
              {error && (
                <div className="login-alert" role="alert">
                  <IconAlertCircle className="mt-0.5 h-4 w-4 shrink-0" />
                  <span className="break-all">{error}</span>
                </div>
              )}
              <button type="submit" disabled={loading} className="btn btn-primary w-full" aria-busy={loading}>
                {loading ? (
                  <>
                    <span className="loading loading-spinner loading-xs"></span>
                    登录中…
                  </>
                ) : (
                  '登录'
                )}
              </button>
            </form>
          </div>

          <p className="mt-4 text-center text-xs opacity-40">数据留在你自己的服务器上 · 不上云</p>
        </div>
      </section>
    </div>
  )
}
