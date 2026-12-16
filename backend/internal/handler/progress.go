// progress.go — 网页播放进度记忆/断点续播 HTTP handler(2026-12-16)。
//
// 端点(都挂认证区, 走会话 + CSRF 中间件):
//   GET /api/shares/{id}/progress?path=...  读进度(只读, GET 豁免 CSRF)
//   PUT /api/shares/{id}/progress           存进度 {path, position_sec, duration_sec}
//
// 安全: 权限/路径校验全部在 service 层 progressservice.go 完成
// (RBAC CanRead + 目录级 ACL + fsafe 防穿越 + 存在性/非目录 + .trash/临时文件拦截)。
// 错误映射(不许落 500):
//   ErrForbidden/ErrPermission/fsafe.ErrPathEscape/fsafe.ErrOutsideACL → 403
//   ErrNotFound/ErrTmpFile → 404
//   ErrIsDir/ErrProgressInvalid/坏 JSON → 400
// 高频接口: 成功路径不写审计日志(防刷爆 audit 通道), 只记错误日志。
package handler

import (
	"errors"
	"net/http"

	"github.com/lang/samba-web-platform/backend/internal/fsafe"
	"github.com/lang/samba-web-platform/backend/internal/middleware"
	"github.com/lang/samba-web-platform/backend/internal/service"
)

// progressGet 处理 GET /api/shares/{id}/progress?path=...
// 返回 {position_sec, duration_sec}; 无记录返回 0/0。
func (a *API) progressGet(w http.ResponseWriter, r *http.Request) {
	sess, _ := middleware.SessionUser(r.Context())
	if sess == nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	shareID := r.PathValue("id")
	if shareID == "" {
		writeErr(w, http.StatusBadRequest, "share id required")
		return
	}
	userPath := r.URL.Query().Get("path")
	p, err := a.Progress.Get(sess.UserID, shareID, userPath)
	if err != nil {
		a.progressError(w, r, sess.UserID, shareID, userPath, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

// progressPutReq PUT body: {path, position_sec, duration_sec}。
type progressPutReq struct {
	Path        string  `json:"path"`
	PositionSec float64 `json:"position_sec"`
	DurationSec float64 `json:"duration_sec"`
}

// progressPut 处理 PUT /api/shares/{id}/progress(CSRF 由中间件强制)。
// upsert 语义; 播完(position >= duration*0.95)或 position=0 由 service 层
// 删行(下次从头播)。
func (a *API) progressPut(w http.ResponseWriter, r *http.Request) {
	sess, _ := middleware.SessionUser(r.Context())
	if sess == nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	shareID := r.PathValue("id")
	if shareID == "" {
		writeErr(w, http.StatusBadRequest, "share id required")
		return
	}
	var req progressPutReq
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if err := a.Progress.Save(sess.UserID, shareID, req.Path, req.PositionSec, req.DurationSec); err != nil {
		a.progressError(w, r, sess.UserID, shareID, req.Path, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// progressDelete 处理 DELETE /api/shares/{id}/progress?path=...(清进度, 幂等)。
func (a *API) progressDelete(w http.ResponseWriter, r *http.Request) {
	sess, _ := middleware.SessionUser(r.Context())
	if sess == nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	shareID := r.PathValue("id")
	if shareID == "" {
		writeErr(w, http.StatusBadRequest, "share id required")
		return
	}
	userPath := r.URL.Query().Get("path")
	if err := a.Progress.Delete(sess.UserID, shareID, userPath); err != nil {
		a.progressError(w, r, sess.UserID, shareID, userPath, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// progressError 统一错误映射(与 handleFileError 同风格; 具体分支排在宽哨兵之前)。
// 只记错误日志(slog Warn), 不写审计 — 播放进度是高频写入, 刷审计没意义。
func (a *API) progressError(w http.ResponseWriter, r *http.Request, userID, shareID, userPath string, err error) {
	status := http.StatusInternalServerError
	msg := "internal error"

	switch {
	case errors.Is(err, service.ErrForbidden):
		status = http.StatusForbidden
		msg = "access denied to this share"
	case errors.Is(err, fsafe.ErrOutsideACL):
		status = http.StatusForbidden
		msg = "access denied: path outside allowed directory"
	case errors.Is(err, fsafe.ErrPathEscape):
		status = http.StatusForbidden
		msg = "path traversal detected"
	case errors.Is(err, service.ErrPermission):
		status = http.StatusForbidden
		msg = "permission denied: no read permission on this share"
	case errors.Is(err, service.ErrNotFound):
		status = http.StatusNotFound
		msg = "file or directory not found"
	case errors.Is(err, service.ErrTmpFile):
		status = http.StatusNotFound
		msg = "file or directory not found"
	case errors.Is(err, service.ErrIsDir):
		status = http.StatusBadRequest
		msg = "path is a directory"
	case errors.Is(err, service.ErrProgressInvalid):
		status = http.StatusBadRequest
		msg = "invalid progress parameters"
	}

	a.Logger.Warn("progress operation failed", "share", shareID, "path", userPath, "err", err)
	writeErr(w, status, msg)
}
