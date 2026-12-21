import { Routes, Route, Navigate } from 'react-router-dom'
import { useAuth } from './lib/auth'
import LoginPage from './pages/Login'
import SharesPage from './pages/Shares'
import FilesPage from './pages/Files'
import SearchPage from './pages/Search'
import AuditPage from './pages/Audit'
import AdminPage from './pages/Admin'
import TrashPage from './pages/Trash'

export default function App() {
  const { user, loading } = useAuth()

  if (loading) {
    return (
      <div className="flex h-screen items-center justify-center">
        <div className="flex items-center gap-2 opacity-60">
          <span className="loading loading-spinner loading-sm"></span>
          加载中…
        </div>
      </div>
    )
  }

  return (
    <Routes>
      <Route
        path="/login"
        element={user ? <Navigate to="/shares" replace /> : <LoginPage />}
      />
      <Route
        path="/shares"
        element={user ? <SharesPage /> : <Navigate to="/login" replace />}
      />
      <Route
        path="/files/:shareId"
        element={user ? <FilesPage /> : <Navigate to="/login" replace />}
      />
      {/* 文件/目录名搜索(2026-12-21): 所有登录用户可见; ?share=<id> 参数
          来自 Files 页搜索入口(默认仅当前共享)。后端 RBAC+ACL 强制过滤,
          路由守卫只是 UX。 */}
      <Route
        path="/search"
        element={user ? <SearchPage /> : <Navigate to="/login" replace />}
      />
      {/* 回收站(Soft Delete, 2026-12-12): 所有登录用户可见自己的删除记录;
          条目可见性由后端强制(本人或 admin), 路由守卫只是 UX */}
      <Route
        path="/trash"
        element={user ? <TrashPage /> : <Navigate to="/login" replace />}
      />
      {/* RBAC(2026-12-11): /audit 与 /admin 仅 admin 角色可见 —
          路由层守卫只是 UX, 后端 API 有强制 403 二次校验 */}
      <Route
        path="/audit"
        element={user?.is_admin ? <AuditPage /> : <Navigate to="/shares" replace />}
      />
      <Route
        path="/admin"
        element={user?.is_admin ? <AdminPage /> : <Navigate to="/shares" replace />}
      />
      <Route path="*" element={<Navigate to={user ? '/shares' : '/login'} replace />} />
    </Routes>
  )
}