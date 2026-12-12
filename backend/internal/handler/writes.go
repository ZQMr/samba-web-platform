// writes.go — 写操作 HTTP handler(阶段 2b): mkdir / rename / delete。
// 所有写操作过 CSRF(POST/DELETE 由中间件强制), 审计成功/失败全记录。
package handler

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/lang/samba-web-platform/backend/internal/audit"
	"github.com/lang/samba-web-platform/backend/internal/fsafe"
	"github.com/lang/samba-web-platform/backend/internal/middleware"
	"github.com/lang/samba-web-platform/backend/internal/service"
)

// mkdir 处理 POST /api/shares/{id}/mkdir  body: {"path": "rel/path"}
func (a *API) mkdir(w http.ResponseWriter, r *http.Request) {
	sess, _ := middleware.SessionUser(r.Context())
	shareID := r.PathValue("id")

	var req struct {
		Path string `json:"path"`
	}
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}

	err := a.Writes.Mkdir(sess.UserID, shareID, req.Path)
	a.auditWrite(r, sess.UserID, sess.Username, "mkdir", shareID, req.Path, err)
	if err != nil {
		a.writeOpError(w, "mkdir", shareID, req.Path, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "created", "path": req.Path})
}

// rename 处理 POST /api/shares/{id}/rename  body: {"old_path": "...", "new_path": "..."}
func (a *API) rename(w http.ResponseWriter, r *http.Request) {
	sess, _ := middleware.SessionUser(r.Context())
	shareID := r.PathValue("id")

	var req struct {
		OldPath string `json:"old_path"`
		NewPath string `json:"new_path"`
	}
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}

	err := a.Writes.Rename(sess.UserID, shareID, req.OldPath, req.NewPath)
	a.auditWrite(r, sess.UserID, sess.Username, "rename", shareID, req.OldPath+" -> "+req.NewPath, err)
	if err != nil {
		a.writeOpError(w, "rename", shareID, req.OldPath+" -> "+req.NewPath, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "renamed", "old_path": req.OldPath, "new_path": req.NewPath})
}

// deleteFile 处理 DELETE /api/shares/{id}/files?path=...&recursive=0|1&confirm=1
// 删除语义(定死):
//   - confirm=1 必须显式带(后端强制二次确认), 缺失 → 400
//   - 目录非空且 recursive!=1 → 409 directory not empty(不静默递归)
//   - recursive=1 显式递归删除
func (a *API) deleteFile(w http.ResponseWriter, r *http.Request) {
	sess, _ := middleware.SessionUser(r.Context())
	shareID := r.PathValue("id")

	userPath := r.URL.Query().Get("path")
	recursive := r.URL.Query().Get("recursive") == "1"
	confirm := r.URL.Query().Get("confirm") == "1"

	detail := "path=" + userPath
	if recursive {
		detail += " recursive=1"
	}

	err := a.Writes.Delete(sess.UserID, shareID, userPath, recursive, confirm)
	a.auditWrite(r, sess.UserID, sess.Username, "delete", shareID, detail, err)
	if err != nil {
		a.writeOpError(w, "delete", shareID, detail, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted", "path": userPath})
}

// auditWrite 写操作审计(成功/失败全记, 失败原因具体化)。
func (a *API) auditWrite(r *http.Request, userID, username, action, shareID, detail string, opErr error) {
	ev := audit.Event{
		UserID:   userID,
		Username: username,
		Action:   action,
		Resource: shareID,
		Detail:   detail,
		IP:       clientIP(r),
		Success:  opErr == nil,
	}
	if opErr != nil {
		ev.Action = action + "_failed"
		ev.Detail = detail + " err=" + opErr.Error()
	}
	a.Audit.Log(ev)
}

// writeOpError 写操作错误 → HTTP 状态码映射。
func (a *API) writeOpError(w http.ResponseWriter, action, shareID, detail string, err error) {
	status := http.StatusInternalServerError
	msg := "internal error"

	switch {
	case errors.Is(err, service.ErrForbidden):
		status = http.StatusForbidden
		msg = "access denied to this share"
	case errors.Is(err, fsafe.ErrOutsideACL):
		// 目录级 ACL(2026-12-11): 写目标落在授权子树之外 → 403。
		status = http.StatusForbidden
		msg = "access denied: path outside allowed directory"
	case errors.Is(err, service.ErrPermission):
		// 2026-12-09: 底层 CIFS/SMB 权限拒绝(EACCES/EPERM) → 403, 不再 500。
		// 前端展示"没有写入/删除权限"。
		status = http.StatusForbidden
		msg = "permission denied: no write/delete permission on this share"
	case errors.Is(err, fsafe.ErrPathEscape):
		status = http.StatusForbidden
		msg = "path traversal detected"
	case errors.Is(err, fsafe.ErrParentMissing):
		status = http.StatusBadRequest
		msg = "parent directory does not exist"
	case errors.Is(err, fsafe.ErrEmptyPath):
		status = http.StatusBadRequest
		msg = "path is required"
	case errors.Is(err, service.ErrExist):
		status = http.StatusConflict
		msg = "target already exists"
	case errors.Is(err, service.ErrDirNotEmpty):
		status = http.StatusConflict
		msg = "directory not empty (use recursive=1 to delete)"
	case errors.Is(err, service.ErrConfirmNeeded):
		status = http.StatusBadRequest
		msg = "explicit confirm=1 required"
	case errors.Is(err, service.ErrSourceMissing):
		status = http.StatusNotFound
		msg = "file or directory not found"
	case errors.Is(err, service.ErrUploadInProgress):
		status = http.StatusConflict
		msg = "upload in progress on this path"
	case errors.Is(err, service.ErrNotFound):
		status = http.StatusNotFound
		msg = "not found"
	}

	a.Logger.Warn("write operation failed", "action", action, "share", shareID, "detail", detail, "err", err)
	writeErr(w, status, msg)
}

// decodeJSONBody 解码 JSON body(限 64KB, 写操作 body 很小)。
func decodeJSONBody(w http.ResponseWriter, r *http.Request, v any) error {
	return json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(v)
}