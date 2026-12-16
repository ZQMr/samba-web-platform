import { createContext, useContext, useEffect, useState, ReactNode } from 'react'
import { useNavigate } from 'react-router-dom'
import { api, Me, setSessionExpiredHandler } from './api'

interface AuthCtx {
  user: Me | null
  loading: boolean
  setUser: (u: Me | null) => void
  refresh: () => Promise<void>
  logout: () => Promise<void>
}

const Ctx = createContext<AuthCtx>(null!)

export function AuthProvider({ children }: { children: ReactNode }) {
  const [user, setUser] = useState<Me | null>(null)
  const [loading, setLoading] = useState(true)
  const nav = useNavigate()

  // FE-RT2(2026-12-16): 注入 401 处理器 — 会话过期时清 user 状态并跳
  // /login(路由守卫在 user=null 时本就会弹回登录页, 这里是显式加速)。
  // 初始 /api/me 的 401(未登录)也会触发: 此时清 null+跳 /login 无副作用。
  useEffect(() => {
    setSessionExpiredHandler(() => {
      setUser(null)
      nav('/login', { replace: true })
    })
    return () => setSessionExpiredHandler(null)
  }, [nav])

  const refresh = async () => {
    try {
      const me = await api.me()
      setUser(me)
    } catch {
      setUser(null)
    }
  }

  useEffect(() => {
    refresh().finally(() => setLoading(false))
  }, [])

  const logout = async () => {
    await api.logout().catch(() => {})
    setUser(null)
  }

  return (
    <Ctx.Provider value={{ user, loading, setUser, refresh, logout }}>
      {children}
    </Ctx.Provider>
  )
}

export const useAuth = () => useContext(Ctx)

// ---- RBAC 辅助(2026-12-11) ----

// roleLabel 个人中心显示的角色名列表(空数组→"无角色")。
export function roleLabel(user: Me | null): string {
  if (!user?.roles || user.roles.length === 0) return '无角色'
  return user.roles.join(' / ')
}