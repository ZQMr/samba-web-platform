// transfers.go — 移动/复制 HTTP handler(2026-12-16)。
//
// 端点:
//   POST /api/transfers            body: {mode, src_share_id, src_path, dst_share_id, dst_dir}
//     - 同共享移动: 同步 os.Rename, 200 {status:"moved"}(零拷贝, 不落任务表);
//     - 复制/跨共享移动: 202 {task} 异步任务, 前端轮询 status 端点。
//   GET  /api/transfers            当前用户任务列表(最近 50)。
//   GET  /api/transfers/{id}       单任务状态(轮询; 归属校验, 越权 404)。
//
// 所有写操作过 CSRF(POST 由中间件强制); 审计成功/失败全记录
// (同步路径在 handler 记; 异步终态由 TransferService.SetTransferAuditor 记)。
package handler

import (
	"errors"
	"net/http"
	"strings"

	"github.com/lang/samba-web-platform/backend/internal/fsafe"
	"github.com/lang/samba-web-platform/backend/internal/middleware"
	"github.com/lang/samba-web-platform/backend/internal/service"
)
// transferStart 处理 POST /api/transfers。
func (a *API) transferStart(w http.ResponseWriter, r *http.Request) {
	sess, _ := middleware.SessionUser(r.Context())

	var req struct {
		Mode       string `json:"mode"` // copy | move
		SrcShareID string `json:"src_share_id"`
		SrcPath    string `json:"src_path"`
		DstShareID string `json:"dst_share_id"`
		DstDir     string `json:"dst_dir"`
	}
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.Mode != "copy" && req.Mode != "move" {
		writeErr(w, http.StatusBadRequest, "mode must be copy or move")
		return
	}
	if req.SrcShareID == "" || req.SrcPath == "" || req.DstShareID == "" {
		writeErr(w, http.StatusBadRequest, "src_share_id/src_path/dst_share_id required")
		return
	}

	// 同共享移动 → 同步 os.Rename(原子零拷贝, 秒回)
	if req.Mode == "move" && req.SrcShareID == req.DstShareID {
		// 防自嵌(Rename 本身不查): 目标是源本身/子目录 → 400(字符串级, 不查 fs)
		if nestErr := service.SelfNestGuard(req.SrcPath, req.DstDir); nestErr != nil {
			a.auditWrite(r, sess.UserID, sess.Username, "move", req.SrcShareID,
				req.SrcPath+" -> "+req.DstShareID+":"+joinTransferRel(req.DstDir), nestErr)
			a.transferError(w, nestErr)
			return
		}
		dstRel := service.JoinRelTrim(strings.TrimSpace(req.DstDir), pathBaseOf(req.SrcPath))
		err := a.Writes.Rename(sess.UserID, req.SrcShareID, req.SrcPath, dstRel)
		a.auditWrite(r, sess.UserID, sess.Username, "move", req.SrcShareID,
			req.SrcPath+" -> "+req.DstShareID+":"+dstRel, err)
		if err != nil {
			a.writeOpError(w, "move", req.SrcShareID, req.SrcPath+" -> "+dstRel, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "moved", "mode": "move"})
		return
	}

	// 复制 / 跨共享移动 → 异步任务
	task, err := a.Transfers.Start(sess.UserID, req.Mode, req.SrcShareID, req.SrcPath, req.DstShareID, req.DstDir)
	detail := req.Mode + " " + req.SrcShareID + ":" + req.SrcPath + " -> " + req.DstShareID + ":" + joinTransferRel(req.DstDir)
	a.auditWrite(r, sess.UserID, sess.Username, "transfer_"+req.Mode, req.SrcShareID, detail, err)
	if err != nil {
		a.transferError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"status": "accepted", "task": task})
}

// transferGet 处理 GET /api/transfers/{id}(状态轮询)。
func (a *API) transferGet(w http.ResponseWriter, r *http.Request) {
	sess, _ := middleware.SessionUser(r.Context())
	id := r.PathValue("id")
	task, err := a.Transfers.GetTask(sess.UserID, id)
	if err != nil {
		if errors.Is(err, service.ErrTransferTaskNotFound) {
			writeErr(w, http.StatusNotFound, "transfer task not found")
			return
		}
		a.Logger.Warn("transfer get failed", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	writeJSON(w, http.StatusOK, task)
}

// transferList 处理 GET /api/transfers(我的任务列表)。
func (a *API) transferList(w http.ResponseWriter, r *http.Request) {
	sess, _ := middleware.SessionUser(r.Context())
	tasks, err := a.Transfers.ListMyTasks(sess.UserID)
	if err != nil {
		a.Logger.Warn("transfer list failed", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tasks": tasks})
}

// joinTransferRel 归一化目标父目录(审计 detail 用; 文件名即源 basename)。
func joinTransferRel(dstDir string) string {
	d := strings.Trim(strings.TrimSpace(dstDir), "/")
	if d == "" {
		return "/"
	}
	return d
}

// pathBaseOf 取共享内相对路径的最后一级(源文件名)。
func pathBaseOf(p string) string {
	p = strings.TrimRight(p, "/")
	if i := strings.LastIndex(p, "/"); i >= 0 {
		return p[i+1:]
	}
	return p
}

// transferError 传输错误 → HTTP 状态码映射(fail closed: 未知错误 500)。
// 2026-12-16 修(回归组11 11.11/11.12 500 裸抛): 目标父目录缺失/是文件时
// fsafe.ResolveWritePath 先返回 ErrParentMissing / ErrNotDir(包装 ErrPathEscape),
// 此前未映射落到 500; 同时补 fsafe.ErrOutsideACL 与 service.ErrPermission
// (与 writeOpError 同款缺口, 修 class 不修 point)。
func (a *API) transferError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	msg := "transfer failed"
	switch {
	case errors.Is(err, service.ErrForbidden), errors.Is(err, fsafe.ErrOutsideACL):
		status = http.StatusForbidden
		msg = "access denied"
	case errors.Is(err, service.ErrPermission):
		status = http.StatusForbidden
		msg = "permission denied: no write/delete permission on this share"
	case errors.Is(err, fsafe.ErrNotDir):
		// 必须在 ErrPathEscape 之前匹配(ErrNotDir 是它的包装): 父级是文件 → 400
		status = http.StatusBadRequest
		msg = "target parent is not a directory"
	case errors.Is(err, fsafe.ErrPathEscape):
		status = http.StatusForbidden
		msg = "path traversal detected"
	case errors.Is(err, service.ErrExist):
		status = http.StatusConflict
		msg = "target already exists"
	case errors.Is(err, service.ErrUploadInProgress):
		status = http.StatusConflict
		msg = "upload in progress on this path"
	case errors.Is(err, service.ErrSourceMissing):
		status = http.StatusNotFound
		msg = "source not found"
	case errors.Is(err, fsafe.ErrParentMissing), errors.Is(err, service.ErrDstParentMissing):
		status = http.StatusBadRequest
		msg = "target parent directory missing"
	case errors.Is(err, service.ErrDstIsFile):
		status = http.StatusBadRequest
		msg = "target parent is not a directory"
	case errors.Is(err, service.ErrTransferSelfNest):
		status = http.StatusBadRequest
		msg = "cannot move or copy a directory into itself"
	case errors.Is(err, service.ErrTransferTooDeep):
		status = http.StatusBadRequest
		msg = "directory exceeds transfer depth limit"
	case errors.Is(err, service.ErrTransferTooBig):
		status = http.StatusBadRequest
		msg = "transfer exceeds size/file limit"
	case errors.Is(err, service.ErrBadName):
		status = http.StatusBadRequest
		msg = "invalid target name"
	case errors.Is(err, fsafe.ErrEmptyPath):
		status = http.StatusBadRequest
		msg = "path is required"
	}
	a.Logger.Warn("transfer rejected", "err", err)
	writeErr(w, status, msg)
}
