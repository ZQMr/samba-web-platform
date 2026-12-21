// uploads.go — 分片上传 HTTP handler(阶段 3)。
// 四接口: init / put-chunk / status / complete (+ abort)。
// 所有接口: 会话认证 → CSRF(写) → 权限 → 路径安全(在 service 内) → 操作 → 审计。
package handler

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/lang/samba-web-platform/backend/internal/audit"
	"github.com/lang/samba-web-platform/backend/internal/fsafe"
	"github.com/lang/samba-web-platform/backend/internal/middleware"
	"github.com/lang/samba-web-platform/backend/internal/service"
)

// uploadInit 处理 POST /api/uploads/init
// body: {"share_id":"...","path":"...","total_size":123,"chunk_count":2,"overwrite":false}
// overwrite(2026-12-21 显式覆盖): true 时同名已存在文件在合并阶段被原子替换;
// 缺省 false = 既有语义(同名拒绝)。权限/路径校验与普通上传完全一致。
func (a *API) uploadInit(w http.ResponseWriter, r *http.Request) {
	sess, _ := middleware.SessionUser(r.Context())

	var req struct {
		ShareID    string `json:"share_id"`
		Path       string `json:"path"`
		TotalSize  int64  `json:"total_size"`
		ChunkCount int    `json:"chunk_count"`
		Overwrite  bool   `json:"overwrite"`
	}
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.ShareID == "" || req.Path == "" {
		writeErr(w, http.StatusBadRequest, "share_id and path required")
		return
	}

	info, resumed, err := a.Uploads.Init(sess.UserID, req.ShareID, req.Path, req.TotalSize, req.ChunkCount, req.Overwrite)
	if err != nil {
		a.auditUpload(r, sess.UserID, sess.Username, "upload_init_failed", req.ShareID,
			"path="+req.Path+" size="+itoa64(req.TotalSize)+" err="+err.Error(), false)
		a.uploadError(w, err)
		return
	}
	action := "upload_init"
	if resumed {
		action = "upload_init_resumed"
	}
	initDetail := "upload=" + info.UploadID + " path=" + req.Path + " resumed=" + boolStr(resumed)
	if req.Overwrite {
		initDetail += " overwrite=1"
	}
	a.auditUpload(r, sess.UserID, sess.Username, action, req.ShareID, initDetail, true)
	writeJSON(w, http.StatusOK, info)
}

// uploadChunk 处理 PUT /api/uploads/{id}/chunks/{index}
// 头: X-Chunk-Sha256: <hex>(可选但强烈建议); body = 分片二进制直传。
func (a *API) uploadChunk(w http.ResponseWriter, r *http.Request) {
	sess, _ := middleware.SessionUser(r.Context())
	uploadID := r.PathValue("id")
	indexStr := r.PathValue("index")
	index, err := strconv.Atoi(indexStr)
	if err != nil || index < 0 {
		writeErr(w, http.StatusBadRequest, "invalid chunk index")
		return
	}

	// body 限 MaxChunkBody=36MB(与 Nginx client_max_body_size 40m 匹配, 2026-12-09 问题四)
	body := http.MaxBytesReader(w, r.Body, service.MaxChunkBody)
	declared := r.Header.Get("X-Chunk-Sha256")

	info, err := a.Uploads.PutChunk(sess.UserID, uploadID, index, body, declared)
	if err != nil {
		a.auditUpload(r, sess.UserID, sess.Username, "upload_chunk_failed", uploadID,
			"index="+indexStr+" err="+err.Error(), false)
		a.uploadError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

// uploadStatus 处理 GET /api/uploads/{id}/status — 返回缺失片列表(断点续传依据)。
func (a *API) uploadStatus(w http.ResponseWriter, r *http.Request) {
	sess, _ := middleware.SessionUser(r.Context())
	uploadID := r.PathValue("id")
	// 2026-12-11 review P0: 归属校验在 service 层(拿 uploadID 换 owner 比对),
	// 非属主 → ErrUploadOwnership → 403。
	info, err := a.Uploads.Status(sess.UserID, uploadID)
	if err != nil {
		a.uploadError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

// uploadComplete 处理 POST /api/uploads/{id}/complete — 触发合并(异步, 202)。
// 2026-12-09 review 修复: 合并异步化 — 50GB 文件同步合并会挂死 HTTP 请求。
// 现在: 校验+占坑(state=merging) → 202 立即返回 → 后台 goroutine 合并 →
// 前端轮询 GET /api/uploads/{id}/status 看终态(completed / merge_failed)。
func (a *API) uploadComplete(w http.ResponseWriter, r *http.Request) {
	sess, _ := middleware.SessionUser(r.Context())
	uploadID := r.PathValue("id")

	// 2026-12-11 review P0: 归属 + 合并前写权限复查都在 service 层 Complete 内。
	info, err := a.Uploads.Complete(sess.UserID, uploadID)
	if err != nil {
		a.auditUpload(r, sess.UserID, sess.Username, "upload_complete_failed", uploadID,
			"err="+err.Error(), false)
		a.uploadError(w, err)
		return
	}
	a.auditUpload(r, sess.UserID, sess.Username, "upload_complete", uploadID,
		"path="+info.TargetPath+" size="+itoa64(info.TotalSize)+" state="+info.State, true)
	// state=completed → 200(幂等重放: 合并早已完成);
	// state=merging → 202(后台合并进行中, 轮询 status 等终态)。
	status := http.StatusAccepted
	if info.State == "completed" {
		status = http.StatusOK
	}
	writeJSON(w, status, info)
}

// uploadAbort 处理 POST /api/uploads/{id}/abort — 显式放弃。
func (a *API) uploadAbort(w http.ResponseWriter, r *http.Request) {
	sess, _ := middleware.SessionUser(r.Context())
	uploadID := r.PathValue("id")

	if err := a.Uploads.Abort(sess.UserID, uploadID); err != nil {
		a.auditUpload(r, sess.UserID, sess.Username, "upload_abort_failed", uploadID,
			"err="+err.Error(), false)
		a.uploadError(w, err)
		return
	}
	a.auditUpload(r, sess.UserID, sess.Username, "upload_abort", uploadID, "", true)
	writeJSON(w, http.StatusOK, map[string]string{"status": "aborted"})
}

// auditUpload 上传审计(成功/失败全记)。
func (a *API) auditUpload(r *http.Request, userID, username, action, resource, detail string, ok bool) {
	a.Audit.Log(audit.Event{
		UserID:   userID,
		Username: username,
		Action:   action,
		Resource: resource,
		Detail:   detail,
		IP:       clientIP(r),
		Success:  ok,
	})
}

// uploadError 上传错误 → HTTP 状态码。
func (a *API) uploadError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	msg := "internal error"
	switch {
	case errors.Is(err, service.ErrUploadNotFound):
		status = http.StatusNotFound
		msg = "upload not found"
	case errors.Is(err, service.ErrUploadOwnership):
		// 2026-12-11 review P0: 拿别人的 uploadID 操作 → 403(不再当 404 装死,
		// 也不当 500; 审计会记下这次越权尝试)。
		status = http.StatusForbidden
		msg = "upload does not belong to current user"
	case errors.Is(err, service.ErrForbidden):
		status = http.StatusForbidden
		msg = "access denied to this share"
	case errors.Is(err, service.ErrPermission):
		// 2026-12-09: 上传合并落盘时底层权限拒绝 → 403, 不再 500。
		status = http.StatusForbidden
		msg = "permission denied: no write permission on this share"
	case errors.Is(err, service.ErrUploadConflict):
		status = http.StatusConflict
		msg = "upload conflict (active upload exists or target taken)"
	case errors.Is(err, service.ErrChunkMismatch):
		status = http.StatusConflict
		msg = "chunk checksum mismatch (re-upload this chunk)"
	case errors.Is(err, service.ErrChunksMissing):
		status = http.StatusConflict
		msg = "chunks missing (see status)"
	case errors.Is(err, service.ErrUploadTooLarge):
		status = http.StatusBadRequest
		msg = "upload size invalid or exceeds limit"
	case errors.Is(err, service.ErrInsufficientSpace):
		status = http.StatusBadRequest
		msg = "insufficient free space on share"
	case errors.Is(err, service.ErrUploadInProgress):
		status = http.StatusConflict
		msg = "upload in progress on this path"
	case errors.Is(err, service.ErrUploadNotComplete):
		status = http.StatusConflict
		msg = "upload not in uploading state"
	case errors.Is(err, fsafe.ErrOutsideACL):
		// 目录级 ACL(2026-12-11): 上传目标落在授权子树之外 → 403。
		status = http.StatusForbidden
		msg = "access denied: path outside allowed directory"
	case strings.Contains(err.Error(), "escapes share root"):
		status = http.StatusForbidden
		msg = "path traversal detected"
	}
	a.Logger.Warn("upload operation failed", "err", err)
	writeErr(w, status, msg)
}

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}