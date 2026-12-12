// admin.go — RBAC 管理接口(2026-12-11 新增)。全部 admin-only。
//
// 安全红线(必须后端强制, 前端隐藏入口只是 UX):
//   - requireAdmin: 每个 handler 第一步走 RBAC.IsAdmin(角色链判定),
//     非管理员一律 403 — 普通用户直接构造请求也别想绕过;
//   - admin 保留角色不可删除/改名/降级(最后一个 admin 不可被摘除);
//   - 密码只进 bcrypt hash, 绝不落日志/审计明文;
//   - 所有写操作过 CSRF 中间件(POST/PUT/DELETE 由全局链强制)。
package handler

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"

	"github.com/lang/samba-web-platform/backend/internal/audit"
	"github.com/lang/samba-web-platform/backend/internal/fsafe"
	"github.com/lang/samba-web-platform/backend/internal/middleware"
	"github.com/lang/samba-web-platform/backend/internal/model"
	"github.com/lang/samba-web-platform/backend/internal/repository"
	"github.com/lang/samba-web-platform/backend/internal/service"
)

// requireAdmin 管理接口统一门禁。返回 true 表示已放行;
// false 时已写 401/403 响应, 调用方必须立即 return。
func (a *API) requireAdmin(w http.ResponseWriter, r *http.Request) bool {
	sess, _ := middleware.SessionUser(r.Context())
	if sess == nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return false
	}
	if !a.RBAC.IsAdmin(sess.UserID) {
		writeErr(w, http.StatusForbidden, "admin only")
		return false
	}
	return true
}

// sessionUserID / sessionUsername 审计事件取当前会话身份(防御性判空)。
func sessionUserID(r *http.Request) string {
	if sess, ok := middleware.SessionUser(r.Context()); ok && sess != nil {
		return sess.UserID
	}
	return ""
}

func sessionUsername(r *http.Request) string {
	if sess, ok := middleware.SessionUser(r.Context()); ok && sess != nil {
		return sess.Username
	}
	return ""
}

// ---------- 角色管理 ----------

// adminListRoles GET /api/admin/roles — 角色列表(含每角色共享授权摘要)。
func (a *API) adminListRoles(w http.ResponseWriter, r *http.Request) {
	if !a.requireAdmin(w, r) {
		return
	}
	roles, err := a.Roles.List()
	if err != nil {
		a.Logger.Error("admin list roles", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	type roleView struct {
		model.Role
		Shares []model.RoleShareAccess `json:"shares"`
	}
	out := make([]roleView, 0, len(roles))
	for _, rl := range roles {
		accs, err := a.RoleAccess.ListByRole(rl.ID)
		if err != nil {
			a.Logger.Error("admin role shares", "err", err, "role", rl.Name)
			accs = []model.RoleShareAccess{}
		}
		out = append(out, roleView{Role: rl, Shares: accs})
	}
	writeJSON(w, http.StatusOK, map[string]any{"roles": out})
}

// adminCreateRole POST /api/admin/roles body: {name, display_name, description}
func (a *API) adminCreateRole(w http.ResponseWriter, r *http.Request) {
	if !a.requireAdmin(w, r) {
		return
	}
	var req struct {
		Name        string `json:"name"`
		DisplayName string `json:"display_name"`
		Description string `json:"description"`
	}
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	rl, err := a.RBAC.CreateRole(req.Name, strings.TrimSpace(req.DisplayName), strings.TrimSpace(req.Description))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	a.Audit.Log(audit.Event{
		UserID: sessionUserID(r), Username: sessionUsername(r), Action: "admin_role_create",
		Resource: rl.Name, Detail: "id=" + rl.ID, IP: clientIP(r), Success: true,
	})
	writeJSON(w, http.StatusOK, rl)
}

// adminUpdateRole PUT /api/admin/roles/{id} body: {display_name, description}
func (a *API) adminUpdateRole(w http.ResponseWriter, r *http.Request) {
	if !a.requireAdmin(w, r) {
		return
	}
	var req struct {
		DisplayName string `json:"display_name"`
		Description string `json:"description"`
	}
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	rl, err := a.RBAC.UpdateRole(r.PathValue("id"), strings.TrimSpace(req.DisplayName), strings.TrimSpace(req.Description))
	if err != nil {
		if errors.Is(err, service.ErrRoleNotFound) {
			writeErr(w, http.StatusNotFound, "role not found")
			return
		}
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	a.Audit.Log(audit.Event{
		UserID: sessionUserID(r), Username: sessionUsername(r), Action: "admin_role_update",
		Resource: rl.Name, IP: clientIP(r), Success: true,
	})
	writeJSON(w, http.StatusOK, rl)
}

// adminDeleteRole DELETE /api/admin/roles/{id} — 保留 admin 角色拒删(403)。
func (a *API) adminDeleteRole(w http.ResponseWriter, r *http.Request) {
	if !a.requireAdmin(w, r) {
		return
	}
	id := r.PathValue("id")
	err := a.RBAC.DeleteRole(id)
	switch {
	case err == nil:
	case errors.Is(err, service.ErrRoleNotFound):
		writeErr(w, http.StatusNotFound, "role not found")
		return
	case errors.Is(err, service.ErrBuiltinProtected):
		writeErr(w, http.StatusForbidden, "builtin role cannot be deleted")
		return
	default:
		a.Logger.Error("admin delete role", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	a.Audit.Log(audit.Event{
		UserID: sessionUserID(r), Username: sessionUsername(r), Action: "admin_role_delete",
		Resource: id, IP: clientIP(r), Success: true,
	})
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// adminRoleShares GET /api/admin/roles/{id}/shares — 角色的共享授权列表。
func (a *API) adminRoleShares(w http.ResponseWriter, r *http.Request) {
	if !a.requireAdmin(w, r) {
		return
	}
	accs, err := a.RoleAccess.ListByRole(r.PathValue("id"))
	if err != nil {
		a.Logger.Error("admin role shares", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"access": accs})
}

// adminSetRoleShares PUT /api/admin/roles/{id}/shares
// body: {grants: [{share_id, can_read, can_write, allowed_path?}, ...]} — 全量覆盖语义。
// allowed_path(目录级 ACL, 2026-12-11): 省略/""="/"=整盘; "/MUSIC"=仅限该子树。
// 非法值(含 ".."/空字节/反斜杠)由 service 层 NormalizeACLPath 拒收 → 400。
func (a *API) adminSetRoleShares(w http.ResponseWriter, r *http.Request) {
	if !a.requireAdmin(w, r) {
		return
	}
	var req struct {
		Grants []struct {
			ShareID     string `json:"share_id"`
			CanRead     bool   `json:"can_read"`
			CanWrite    bool   `json:"can_write"`
			AllowedPath string `json:"allowed_path"`
		} `json:"grants"`
	}
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	roleID := r.PathValue("id")
	grants := make([]model.RoleShareAccess, 0, len(req.Grants))
	for _, g := range req.Grants {
		g.ShareID = strings.TrimSpace(g.ShareID)
		if g.ShareID == "" {
			continue
		}
		grants = append(grants, model.RoleShareAccess{
			RoleID: roleID, ShareID: g.ShareID, CanRead: g.CanRead, CanWrite: g.CanWrite,
			AllowedPath: strings.TrimSpace(g.AllowedPath),
		})
	}
	if err := a.RBAC.SetRoleShareAccess(roleID, grants); err != nil {
		if errors.Is(err, service.ErrRoleNotFound) {
			writeErr(w, http.StatusNotFound, "role not found")
			return
		}
		if errors.Is(err, service.ErrShareNotFound) || errors.Is(err, fsafe.ErrACLInvalid) {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		a.Logger.Error("admin set role shares", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	detail := "grants=" + itoa(len(grants))
	a.Audit.Log(audit.Event{
		UserID: sessionUserID(r), Username: sessionUsername(r), Action: "admin_role_shares",
		Resource: roleID, Detail: detail, IP: clientIP(r), Success: true,
	})
	writeJSON(w, http.StatusOK, map[string]any{"status": "updated", "count": len(grants)})
}

// ---------- 用户管理 ----------

// adminListUsers GET /api/admin/users — 用户列表(含角色名)。
func (a *API) adminListUsers(w http.ResponseWriter, r *http.Request) {
	if !a.requireAdmin(w, r) {
		return
	}
	users, err := a.Users.List()
	if err != nil {
		a.Logger.Error("admin list users", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	type userView struct {
		model.User
		Roles []string `json:"roles"`
	}
	out := make([]userView, 0, len(users))
	for i := range users {
		u := users[i]
		roleNames := []string{}
		if roles, err := a.RBAC.UserRoles(u.ID); err == nil {
			for _, rl := range roles {
				name := rl.DisplayName
				if name == "" {
					name = rl.Name
				}
				roleNames = append(roleNames, name)
			}
		}
		out = append(out, userView{User: u, Roles: roleNames})
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": out})
}

// adminCreateUser POST /api/admin/users body: {username, password, display_name, role_ids?}
// 密码最少 8 位; 创建后可立即绑角色(role_ids 可选)。
func (a *API) adminCreateUser(w http.ResponseWriter, r *http.Request) {
	if !a.requireAdmin(w, r) {
		return
	}
	var req struct {
		Username    string   `json:"username"`
		Password    string   `json:"password"`
		DisplayName string   `json:"display_name"`
		RoleIDs     []string `json:"role_ids"`
	}
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	if req.Username == "" || len(req.Password) < 8 {
		writeErr(w, http.StatusBadRequest, "username required and password must be at least 8 chars")
		return
	}
	if _, err := a.Users.GetByUsername(req.Username); err == nil {
		writeErr(w, http.StatusConflict, "username already exists")
		return
	} else if !errors.Is(err, repository.ErrNotFound) {
		a.Logger.Error("admin create user lookup", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), a.Cfg.Auth.BcryptCost)
	if err != nil {
		a.Logger.Error("bcrypt hash", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	now := time.Now().UTC()
	u := &model.User{
		ID:           uuid.NewString(),
		Username:     req.Username,
		DisplayName:  strings.TrimSpace(req.DisplayName),
		PasswordHash: string(hash),
		AuthSource:   "local",
		Status:       "active",
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := a.Users.Create(u); err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			writeErr(w, http.StatusConflict, "username already exists")
			return
		}
		a.Logger.Error("admin create user", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	for _, rid := range req.RoleIDs {
		rid = strings.TrimSpace(rid)
		if rid == "" {
			continue
		}
		if err := a.RBAC.AssignRole(u.ID, rid); err != nil {
			a.Logger.Error("assign role on create", "err", err, "role", rid)
		}
	}
	a.Audit.Log(audit.Event{
		UserID: sessionUserID(r), Username: sessionUsername(r), Action: "admin_user_create",
		Resource: u.Username, Detail: "id=" + u.ID + " roles=" + itoa(len(req.RoleIDs)), IP: clientIP(r), Success: true,
	})
	writeJSON(w, http.StatusOK, map[string]any{"id": u.ID, "username": u.Username})
}

// adminResetPassword POST /api/admin/users/{id}/password body: {password}
func (a *API) adminResetPassword(w http.ResponseWriter, r *http.Request) {
	if !a.requireAdmin(w, r) {
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if len(req.Password) < 8 {
		writeErr(w, http.StatusBadRequest, "password must be at least 8 chars")
		return
	}
	userID := r.PathValue("id")
	target, err := a.Users.GetByID(userID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "user not found")
			return
		}
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), a.Cfg.Auth.BcryptCost)
	if err != nil {
		a.Logger.Error("bcrypt hash", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	if err := a.Users.UpdatePassword(userID, string(hash), time.Now().UTC(), false); err != nil {
		a.Logger.Error("admin reset password", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	// 改密后踢掉该用户全部会话(防旧会话继续用旧凭证语义活动)
	_ = a.Sessions.KickUser(r.Context(), userID)
	a.Audit.Log(audit.Event{
		UserID: sessionUserID(r), Username: sessionUsername(r), Action: "admin_password_reset",
		Resource: target.Username, IP: clientIP(r), Success: true,
	})
	writeJSON(w, http.StatusOK, map[string]string{"status": "updated"})
}

// adminUserRoles GET /api/admin/users/{id}/roles
func (a *API) adminUserRoles(w http.ResponseWriter, r *http.Request) {
	if !a.requireAdmin(w, r) {
		return
	}
	roles, err := a.RBAC.UserRoles(r.PathValue("id"))
	if err != nil {
		a.Logger.Error("admin user roles", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"roles": roles})
}

// adminAssignRole POST /api/admin/users/{id}/roles body: {role_id}
func (a *API) adminAssignRole(w http.ResponseWriter, r *http.Request) {
	if !a.requireAdmin(w, r) {
		return
	}
	var req struct {
		RoleID string `json:"role_id"`
	}
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	userID := r.PathValue("id")
	if _, err := a.Users.GetByID(userID); err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "user not found")
			return
		}
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	if err := a.RBAC.AssignRole(userID, strings.TrimSpace(req.RoleID)); err != nil {
		if errors.Is(err, service.ErrRoleNotFound) {
			writeErr(w, http.StatusNotFound, "role not found")
			return
		}
		a.Logger.Error("admin assign role", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	a.Audit.Log(audit.Event{
		UserID: sessionUserID(r), Username: sessionUsername(r), Action: "admin_role_assign",
		Resource: userID, Detail: "role=" + req.RoleID, IP: clientIP(r), Success: true,
	})
	writeJSON(w, http.StatusOK, map[string]string{"status": "assigned"})
}

// adminUnassignRole DELETE /api/admin/users/{id}/roles/{roleId}
// 保护: 最后一个 admin 不可被摘除(403)。
func (a *API) adminUnassignRole(w http.ResponseWriter, r *http.Request) {
	if !a.requireAdmin(w, r) {
		return
	}
	userID := r.PathValue("id")
	roleID := r.PathValue("roleId")
	err := a.RBAC.UnassignRole(userID, roleID)
	switch {
	case err == nil:
	case errors.Is(err, service.ErrRoleNotFound):
		writeErr(w, http.StatusNotFound, "role not found")
		return
	case errors.Is(err, service.ErrLastAdmin):
		writeErr(w, http.StatusForbidden, "cannot remove the last admin")
		return
	default:
		a.Logger.Error("admin unassign role", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	a.Audit.Log(audit.Event{
		UserID: sessionUserID(r), Username: sessionUsername(r), Action: "admin_role_unassign",
		Resource: userID, Detail: "role=" + roleID, IP: clientIP(r), Success: true,
	})
	writeJSON(w, http.StatusOK, map[string]string{"status": "unassigned"})
}

// 编译期断言: json 用于 body 解码依赖(显式引用防未用 import)。
var _ = json.Marshal
