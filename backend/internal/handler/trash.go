// trash.go — 回收站 HTTP handler(Soft Delete, 2026-12-12)。
// 路由(全部挂会话+CSRF 链内):
//   GET    /api/trash                列出本人删除的条目(admin 看全部)
//   POST   /api/trash/{id}/restore   恢复到原路径
//   DELETE /api/trash/{id}           彻底删除(.trash 内物理抹除)
// 安全不变量: 后端强制可见性校验(本人或 admin), 越权统一 404 防探测;
// 前端隐藏入口只是 UX。恢复走 RBAC+allowed_path 复查; 彻底删除经
// fsafe.ResolvePath + withinTrash 双保险锁定 .trash 目录内。
package handler

import (
	"errors"
	"net/http"

	"github.com/lang/samba-web-platform/backend/internal/middleware"
	"github.com/lang/samba-web-platform/backend/internal/service"
)

// trashList 处理 GET /api/trash。
func (a *API) trashList(w http.ResponseWriter, r *http.Request) {
	sess, _ := middleware.SessionUser(r.Context())
	items, err := a.Trash.ListTrash(sess.UserID)
	if err != nil {
		a.Logger.Warn("trash list failed", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	if items == nil {
		items = []service.TrashItem{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// trashRestore 处理 POST /api/trash/{id}/restore。
func (a *API) trashRestore(w http.ResponseWriter, r *http.Request) {
	sess, _ := middleware.SessionUser(r.Context())
	itemID := r.PathValue("id")

	_, err := a.Trash.Restore(sess.UserID, itemID)
	a.auditWrite(r, sess.UserID, sess.Username, "trash_restore", "", "item="+itemID, err)
	if err != nil {
		a.trashError(w, "restore", itemID, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "restored", "id": itemID})
}

// trashPurge 处理 DELETE /api/trash/{id}(彻底删除)。
func (a *API) trashPurge(w http.ResponseWriter, r *http.Request) {
	sess, _ := middleware.SessionUser(r.Context())
	itemID := r.PathValue("id")

	err := a.Trash.Purge(sess.UserID, itemID)
	a.auditWrite(r, sess.UserID, sess.Username, "trash_purge", "", "item="+itemID, err)
	if err != nil {
		a.trashError(w, "purge", itemID, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "purged", "id": itemID})
}

// trashError 回收站操作错误 → HTTP 状态码映射。
func (a *API) trashError(w http.ResponseWriter, action, itemID string, err error) {
	status := http.StatusInternalServerError
	msg := "internal error"
	switch {
	case errors.Is(err, service.ErrTrashItemNotFound):
		// 与越权统一 404: 不泄露"记录存在但你无权看"
		status = http.StatusNotFound
		msg = "trash item not found"
	case errors.Is(err, service.ErrTrashTargetOccupied):
		status = http.StatusConflict
		msg = "restore target path already occupied"
	case errors.Is(err, service.ErrForbidden):
		status = http.StatusForbidden
		msg = "access denied to this share"
	case errors.Is(err, service.ErrPermission):
		status = http.StatusForbidden
		msg = "permission denied on underlying storage"
	}
	a.Logger.Warn("trash operation failed", "action", action, "item", itemID, "err", err)
	writeErr(w, status, msg)
}