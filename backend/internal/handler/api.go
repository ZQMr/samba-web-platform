// Package handler HTTP 处理层: 只做编解码与路由, 业务在 service 层。
package handler

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/lang/samba-web-platform/backend/internal/audit"
	"github.com/lang/samba-web-platform/backend/internal/auth"
	"github.com/lang/samba-web-platform/backend/internal/config"
	"github.com/lang/samba-web-platform/backend/internal/middleware"
	"github.com/lang/samba-web-platform/backend/internal/model"
	"github.com/lang/samba-web-platform/backend/internal/repository"
	"github.com/lang/samba-web-platform/backend/internal/service"
	"github.com/lang/samba-web-platform/backend/internal/streamaudit"
)

// API 聚合所有依赖。
type API struct {
	Cfg      *config.Config
	Provider auth.AuthProvider
	Users    *repository.UserRepo
	Sessions *service.SessionService
	Shares   *service.ShareService
	Files    *service.FileService
	Writes   *service.WriteService
	Uploads  *service.UploadService
	Audit    *audit.Logger
	CSRFSec  []byte
	// StreamSec 是 stream-token 签名子密钥(从 cookie secret 派生, 见 crypto.go)。
	// 用于本地播放器临时直链的 HMAC 签名与校验。
	StreamSec []byte
	// RBAC 权限解析服务(2026-12-11): IsAdmin/角色管理接口的唯一权威源。
	RBAC *service.RBACService
	// Trash 回收站服务(2026-12-12 Soft Delete)。
	Trash *service.TrashService
	// Transfers 移动/复制服务(2026-12-16): 同共享移动同步 + 复制/跨共享异步任务。
	Transfers *service.TransferService
	// Progress 网页播放进度记忆/断点续播(2026-12-16): 按用户隔离的播放位置。
	Progress *service.ProgressService
	// Search 文件/目录名搜索(2026-12-21): 实时有限扫描(超时+条目+深度+结果
	// 四重上限), 无索引无后台任务; 权限与浏览同源(RBAC+目录级ACL+fsafe)。
	Search *service.SearchService
	// StreamAudit 流媒体审计节流器(2026-12-21): 网页在线播放(mode=stream)与
	// 直链拉流的 Range 重复请求按 user+share+path+action 时间窗去重,
	// 窗口内只记一条审计; 真正下载动作永不经过节流器。
	StreamAudit *streamaudit.Throttle
	Roles       *repository.RoleRepo
	RoleAccess  *repository.RoleAccessRepo
	UserRoles   *repository.UserRoleRepo
	Logger      *slog.Logger
}

// Register 注册所有路由。公开端点直接挂; /api/ 前缀挂会话+CSRF 链。
func (a *API) Register(mux *http.ServeMux) {
	// 公开
	mux.HandleFunc("GET /healthz", a.healthz)
	mux.HandleFunc("GET /readyz", a.readyz)
	mux.HandleFunc("POST /api/auth/login", a.login)
	// 临时签名直链: 本地播放器(M3U)场景, 无浏览器 Cookie 也能鉴权下载。
	// 挂在公开区(不走会话中间件), 鉴权由 handler 内部完成:
	// 有效 Session 放行, 否则校验 URL token(HMAC 签名+时效+绑定 share/path)。
	mux.HandleFunc("GET /api/shares/{id}/download", a.download)

	// 认证后(写操作过 CSRF; GET 豁免由 CSRF 中间件内部判断)
	authed := &http.ServeMux{}
	authed.HandleFunc("POST /api/auth/logout", a.logout)
	authed.HandleFunc("POST /api/auth/change-password", a.changePassword)
	authed.HandleFunc("GET /api/me", a.me)
	authed.HandleFunc("GET /api/csrf", a.csrf)
	authed.HandleFunc("GET /api/audit", a.audit)
	authed.HandleFunc("GET /api/shares", a.shares)
	// 文件/目录名搜索(2026-12-21): GET 免 CSRF; 全局搜索只遍历 RBAC 可读共享,
	// 目录级 ACL 过滤+超时/条目/深度/结果四重上限全在 service 层(fail-closed)。
	authed.HandleFunc("GET /api/search", a.search)
	// 轻量容量轮询(2026-12-13): 前端每 5s 拉一次 {share_id, disk_usage},
	// 走 mounter.Usage 的 singleflight+TTL 缓存, 防 CIFS 探针击穿。
	authed.HandleFunc("GET /api/shares/usage", a.sharesUsage)
	authed.HandleFunc("GET /api/shares/{id}/files", a.files)
	authed.HandleFunc("GET /api/shares/{id}/stream-token", a.streamToken)
	// 网页播放进度记忆/断点续播(2026-12-16): GET 读进度(只读)/ PUT 存进度
	// (CSRF 强制)/ DELETE 清进度。权限校验在 service 层(RBAC 读权限即可,
	// 只读用户也可记进度); 高频写入不写审计日志。
	authed.HandleFunc("GET /api/shares/{id}/progress", a.progressGet)
	authed.HandleFunc("PUT /api/shares/{id}/progress", a.progressPut)
	authed.HandleFunc("DELETE /api/shares/{id}/progress", a.progressDelete)
	// 回收站(Soft Delete, 2026-12-12): 列表/恢复/彻底删除。
	// 后端强制可见性校验(本人或 admin), 越权统一 404; 前端隐藏入口只是 UX。
	authed.HandleFunc("GET /api/trash", a.trashList)
	authed.HandleFunc("POST /api/trash/{id}/restore", a.trashRestore)
	authed.HandleFunc("DELETE /api/trash/{id}", a.trashPurge)
	authed.HandleFunc("POST /api/shares/{id}/mkdir", a.mkdir)
	authed.HandleFunc("POST /api/shares/{id}/rename", a.rename)
	authed.HandleFunc("DELETE /api/shares/{id}/files", a.deleteFile)
	// 移动/复制(2026-12-16): 同共享移动同步 rename; 复制/跨共享异步任务+轮询。
	authed.HandleFunc("POST /api/transfers", a.transferStart)
	authed.HandleFunc("GET /api/transfers", a.transferList)
	authed.HandleFunc("GET /api/transfers/{id}", a.transferGet)
	// 阶段3: 分片上传四接口(+abort)
	authed.HandleFunc("POST /api/uploads/init", a.uploadInit)
	authed.HandleFunc("PUT /api/uploads/{id}/chunks/{index}", a.uploadChunk)
	authed.HandleFunc("GET /api/uploads/{id}/status", a.uploadStatus)
	authed.HandleFunc("POST /api/uploads/{id}/complete", a.uploadComplete)
	authed.HandleFunc("POST /api/uploads/{id}/abort", a.uploadAbort)
	// RBAC 管理接口(2026-12-11): 全部 admin-only, handler 内 requireAdmin 强制拦截。
	// 前端隐藏入口只是 UX, 后端这层才是安全边界(普通用户直接构造请求必须 403)。
	authed.HandleFunc("GET /api/admin/roles", a.adminListRoles)
	authed.HandleFunc("POST /api/admin/roles", a.adminCreateRole)
	authed.HandleFunc("PUT /api/admin/roles/{id}", a.adminUpdateRole)
	authed.HandleFunc("DELETE /api/admin/roles/{id}", a.adminDeleteRole)
	authed.HandleFunc("GET /api/admin/roles/{id}/shares", a.adminRoleShares)
	authed.HandleFunc("PUT /api/admin/roles/{id}/shares", a.adminSetRoleShares)
	authed.HandleFunc("GET /api/admin/users", a.adminListUsers)
	authed.HandleFunc("POST /api/admin/users", a.adminCreateUser)
	authed.HandleFunc("POST /api/admin/users/{id}/password", a.adminResetPassword)
	authed.HandleFunc("GET /api/admin/users/{id}/roles", a.adminUserRoles)
	authed.HandleFunc("POST /api/admin/users/{id}/roles", a.adminAssignRole)
	authed.HandleFunc("DELETE /api/admin/users/{id}/roles/{roleId}", a.adminUnassignRole)

	csrf := &middleware.CSRF{Secret: a.CSRFSec}
	sessAuth := &middleware.Auth{Sessions: a.Sessions, CookieName: a.Cfg.Auth.CookieName, Logger: a.Logger}
	mux.Handle("/api/", sessAuth.Wrap(csrf.Wrap(authed)))
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// ---------- 健康检查 ----------

func (a *API) healthz(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// readyz 探测: DB ping + 各挂载点 statfs(带超时)。
// 任一失败返回 503, 但绝不 hang — 挂载点探测超时即判离线。
func (a *API) readyz(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	type check struct {
		Name string `json:"name"`
		OK   bool   `json:"ok"`
	}
	var checks []check

	// DB ping(带 5s 超时, 超时判失败)
	dbOK := false
	dbDone := make(chan bool, 1)
	go func() {
		_, err := a.Shares.ProbeDB(ctx)
		dbDone <- err == nil
	}()
	select {
	case ok := <-dbDone:
		dbOK = ok
	case <-time.After(5 * time.Second):
		a.Logger.Warn("readyz db probe timeout")
	case <-ctx.Done():
	}
	checks = append(checks, check{"db", dbOK})

	// 挂载点探测(全量共享, mounter 内部带 TTL 缓存+单次超时)
	for _, sc := range a.Shares.ProbeAllMounts(ctx) {
		checks = append(checks, check{sc.ShareID, sc.Online})
	}

	allOK := true
	for _, c := range checks {
		if !c.OK {
			allOK = false
		}
	}
	status := http.StatusOK
	if !allOK {
		status = http.StatusServiceUnavailable
	}
	writeJSON(w, status, map[string]any{"checks": checks})
}

// ---------- 认证 ----------

type loginReq struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func (a *API) login(w http.ResponseWriter, r *http.Request) {
	var req loginReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	if req.Username == "" || req.Password == "" {
		writeErr(w, http.StatusBadRequest, "username and password required")
		return
	}
	ip := clientIP(r)
	u, sess, err := a.Sessions.Login(r.Context(), a.Provider, req.Username, req.Password, ip, r.UserAgent())
	if err != nil {
		// 审计: 登录失败(绝不记录密码)
		a.Audit.Log(audit.Event{
			Username: req.Username, Action: "login_failed",
			Detail: errText(err), IP: ip, Success: false,
		})
		// 不区分"用户不存在"与"密码错误" — 统一 401, 防用户枚举
		writeErr(w, http.StatusUnauthorized, "invalid credentials")
		return
	}
	// 会话固定防护: 若请求携带旧 session cookie, 立即销毁旧会话
	if old, err := r.Cookie(a.Cfg.Auth.CookieName); err == nil && old.Value != "" {
		_ = a.Sessions.Logout(old.Value)
	}
	a.setSessionCookie(w, sess.ID, sess.ExpiresAt)
	a.Audit.Log(audit.Event{
		UserID: u.ID, Username: u.Username, Action: "login_success",
		Detail: "session=" + shortID(sess.ID), IP: ip, Success: true,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"user":       a.ginUser(u),
		"expires_at": sess.ExpiresAt,
	})
}

func (a *API) logout(w http.ResponseWriter, r *http.Request) {
	sess, _ := middleware.SessionUser(r.Context())
	cookie, _ := r.Cookie(a.Cfg.Auth.CookieName)
	if sess != nil && cookie != nil {
		_ = a.Sessions.Logout(cookie.Value)
		a.Audit.Log(audit.Event{
			UserID: sess.UserID, Username: sess.Username, Action: "logout",
			Detail: "session=" + shortID(sess.ID), IP: clientIP(r), Success: true,
		})
	}
	http.SetCookie(w, &http.Cookie{
		Name:     a.Cfg.Auth.CookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   a.Cfg.Auth.CookieSecure,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   -1,
	})
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (a *API) me(w http.ResponseWriter, r *http.Request) {
	sess, _ := middleware.SessionUser(r.Context())
	// RBAC(2026-12-11): is_admin 改由角色链判定(不再 username=='admin' 硬编码);
	// roles 字段给前端个人中心显示角色名。fail-closed: 解析出错按非管理员+空角色。
	isAdmin := a.RBAC.IsAdmin(sess.UserID)
	roleNames := []string{}
	if roles, err := a.RBAC.UserRoles(sess.UserID); err == nil {
		for _, rl := range roles {
			name := rl.DisplayName
			if name == "" {
				name = rl.Name
			}
			roleNames = append(roleNames, name)
		}
	}
	// must_change_password: 默认密码强制修改标记(前端引导改密弹窗)
	mustChange := false
	if u, err := a.Users.GetByID(sess.UserID); err == nil {
		mustChange = u.MustChangePassword
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"user_id":              sess.UserID,
		"username":             sess.Username,
		"expires_at":           sess.ExpiresAt,
		"ip":                   sess.IP,
		"is_admin":             isAdmin,
		"roles":                roleNames,
		"must_change_password": mustChange,
	})
}

func (a *API) csrf(w http.ResponseWriter, r *http.Request) {
	sess, _ := middleware.SessionUser(r.Context())
	writeJSON(w, http.StatusOK, map[string]string{"token": csrfToken(a.CSRFSec, sess.ID)})
}

// changePassword 处理 POST /api/auth/change-password body: {old_password, new_password}
// 默认密码强制修改流程(2026-12-11): must_change_password=1 的账号唯一的写接口,
// 改密成功后清标记。必须验旧密码(防会话劫持后直接改密锁死原主)。
func (a *API) changePassword(w http.ResponseWriter, r *http.Request) {
	sess, _ := middleware.SessionUser(r.Context())
	if sess == nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req struct {
		OldPassword string `json:"old_password"`
		NewPassword string `json:"new_password"`
	}
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if len(req.NewPassword) < 8 {
		writeErr(w, http.StatusBadRequest, "new password must be at least 8 chars")
		return
	}
	u, err := a.Users.GetByID(sess.UserID)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	// 验旧密码(恒定时间语义由 bcrypt 保证; 失败不区分原因)
	if err := bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(req.OldPassword)); err != nil {
		a.Audit.Log(audit.Event{
			UserID: u.ID, Username: u.Username, Action: "change_password_failed",
			Detail: "old password mismatch", IP: clientIP(r), Success: false,
		})
		writeErr(w, http.StatusForbidden, "old password incorrect")
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(req.NewPassword), a.Cfg.Auth.BcryptCost)
	if err != nil {
		a.Logger.Error("bcrypt hash", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	// 改密成功: 清 must_change_password 标记
	if err := a.Users.UpdatePassword(u.ID, string(hash), time.Now().UTC(), false); err != nil {
		a.Logger.Error("change password", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	a.Audit.Log(audit.Event{
		UserID: u.ID, Username: u.Username, Action: "change_password",
		IP: clientIP(r), Success: true,
	})
	writeJSON(w, http.StatusOK, map[string]string{"status": "updated"})
}

// ginUser 给登录响应附加角色信息(RBAC 2026-12-11: is_admin 走角色链判定)。
func (a *API) ginUser(u *model.User) map[string]any {
	isAdmin := a.RBAC.IsAdmin(u.ID)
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
	return map[string]any{
		"id":           u.ID,
		"username":     u.Username,
		"display_name": u.DisplayName,
		"auth_source":  u.AuthSource,
		"status":       u.Status,
		"is_admin":     isAdmin,
		"roles":        roleNames,
	}
}

// audit 审计日志查询(仅 admin — RBAC 角色链判定, 不再 username 硬编码)。
// ?limit=N 默认 100, 上限 500。
func (a *API) audit(w http.ResponseWriter, r *http.Request) {
	sess, _ := middleware.SessionUser(r.Context())
	if sess == nil || !a.RBAC.IsAdmin(sess.UserID) {
		writeErr(w, http.StatusForbidden, "admin only")
		return
	}
	limit := 100
	if q := r.URL.Query().Get("limit"); q != "" {
		if n, err := strconv.Atoi(q); err == nil && n > 0 {
			limit = n
		}
	}
	events, err := a.Audit.Query(limit)
	if err != nil {
		a.Logger.Error("audit query", "err", err)
		writeErr(w, http.StatusInternalServerError, "query failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": events})
}

// ---------- 共享列表 ----------

func (a *API) shares(w http.ResponseWriter, r *http.Request) {
	sess, _ := middleware.SessionUser(r.Context())
	views, err := a.Shares.ListForUser(r.Context(), sess.UserID)
	if err != nil {
		a.Logger.Error("list shares", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	detail := "count=" + itoa(len(views))
	for _, v := range views {
		detail += " " + v.ShareID
	}
	a.Audit.Log(audit.Event{
		UserID: sess.UserID, Username: sess.Username, Action: "share_list",
		Detail: detail, IP: clientIP(r), Success: true,
	})
	writeJSON(w, http.StatusOK, map[string]any{"shares": views})
}

// sharesUsage 轻量容量接口(2026-12-13): GET /api/shares/usage。
// 只返回用户可见共享的 {share_id, disk_usage}, 供前端 5s 轮询局部刷新容量条。
// 不写审计日志(轮询频率高, 刷审计没意义); 单盘离线 usage=null 不阻断其他盘;
// 容量采集走 mounter.Usage(singleflight+TTL+超时), 绝不裸调 statfs。
func (a *API) sharesUsage(w http.ResponseWriter, r *http.Request) {
	sess, _ := middleware.SessionUser(r.Context())
	usages, err := a.Shares.UsageForUser(r.Context(), sess.UserID)
	if err != nil {
		a.Logger.Error("list share usage", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"usages": usages})
}

// ---------- helpers ----------

func (a *API) setSessionCookie(w http.ResponseWriter, id string, expires time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name:     a.Cfg.Auth.CookieName,
		Value:    id,
		Path:     "/",
		HttpOnly: true,
		Secure:   a.Cfg.Auth.CookieSecure,
		SameSite: http.SameSiteStrictMode,
		Expires:  expires,
	})
}

func clientIP(r *http.Request) string {
	// Nginx 反代设置 X-Real-IP; 直连(调试)时 fallback RemoteAddr。
	if ip := strings.TrimSpace(r.Header.Get("X-Real-IP")); ip != "" {
		return ip
	}
	if idx := strings.LastIndex(r.RemoteAddr, ":"); idx > 0 {
		return r.RemoteAddr[:idx]
	}
	return r.RemoteAddr
}

// shortID 会话 id 只取前 8 位进审计/日志(防完整会话凭证泄露)。
func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

// csrfToken 派生会话绑定的 CSRF token(与 middleware/csrf.go 同一实现,
// 此处导出给 /api/csrf 端点使用)。
func csrfToken(secret []byte, sessionID string) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(sessionID))
	return hex.EncodeToString(mac.Sum(nil))
}
