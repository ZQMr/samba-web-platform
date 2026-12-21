// search.go — 文件/目录名搜索 HTTP handler(2026-12-21 新增, feat/file-search)。
//
// GET /api/search?q=...&share_id=...&limit=...
// 挂认证区(会话中间件强制, GET 豁免 CSRF — 与 /api/shares 等同级)。
// 参数校验与错误映射在本 handler 收口, 扫描/权限/ACL 逻辑全在
// service.SearchService(fail-closed 契约见 searchservice.go)。
//
// 审计契约(任务书): 每次搜索请求记一条 "search"(成功)或 "search_failed"
// (失败)——绝不按结果条目记、绝不按前端按键记(前端做防抖/显式提交,
// 后端每请求一条即规范语义, 不经节流器)。detail 含 q/结果数/truncated/
// scanned/耗时, 不含任何凭据类内容。
//
// 错误映射(不许落 500 的哨兵全在这里收口):
//   - ErrInvalidQuery / ErrInvalidLimit → 400(参数校验其实已在前面拦截,
//     service 层双保险);
//   - ErrShareDenied → 403 "access denied to this share"(指定共享不存在
//     或无读权限统一文案 — 与 files 通道同款, 不泄露存在性差异);
//   - 其余(DB 出错等) → 500 internal error + WARN 日志。
package handler

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/lang/samba-web-platform/backend/internal/audit"
	"github.com/lang/samba-web-platform/backend/internal/middleware"
	"github.com/lang/samba-web-platform/backend/internal/service"
)

// search 处理 GET /api/search。
func (a *API) search(w http.ResponseWriter, r *http.Request) {
	sess, _ := middleware.SessionUser(r.Context())
	if sess == nil {
		// 认证区理论上已拦截未登录; 防御性兜底(与 me/changePassword 同姿势)。
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	// ---- 参数校验(q 去空格后 1~100 rune; share_id 可选; limit 默认 50 上限 200) ----
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if utf8.RuneCountInString(q) < 1 || utf8.RuneCountInString(q) > service.SearchQueryMaxLen {
		writeErr(w, http.StatusBadRequest, "query required (1-100 characters)")
		return
	}
	shareID := strings.TrimSpace(r.URL.Query().Get("share_id"))
	if len(shareID) > 128 {
		writeErr(w, http.StatusBadRequest, "invalid share_id")
		return
	}
	limit := service.SearchDefaultLimit
	if ls := r.URL.Query().Get("limit"); ls != "" {
		n, err := strconv.Atoi(ls)
		if err != nil || n < 1 || n > service.SearchMaxLimit {
			writeErr(w, http.StatusBadRequest, "limit must be 1-200")
			return
		}
		limit = n
	}

	// ---- 执行搜索(超时/上限/权限全在 service 层; 本 handler 不重复判定) ----
	start := time.Now()
	res, err := a.Search.Search(r.Context(), sess.UserID, q, shareID, limit)
	if err != nil {
		status := http.StatusInternalServerError
		msg := "internal error"
		switch {
		case errors.Is(err, service.ErrInvalidQuery), errors.Is(err, service.ErrInvalidLimit):
			status = http.StatusBadRequest
			msg = "invalid search parameters"
		case errors.Is(err, service.ErrShareDenied):
			status = http.StatusForbidden
			msg = "access denied to this share"
		}
		a.Audit.Log(audit.Event{
			UserID: sess.UserID, Username: sess.Username,
			Action: "search_failed", Resource: shareID,
			Detail: "q=" + q + " err=" + err.Error(),
			IP:     clientIP(r), Success: false,
		})
		a.Logger.Warn("search failed", "user", sess.Username, "share", shareID, "err", err)
		writeErr(w, status, msg)
		return
	}

	// ---- 审计: 每请求一条 search(结果条目/按键永不入账) ----
	a.Audit.Log(audit.Event{
		UserID: sess.UserID, Username: sess.Username,
		Action: "search", Resource: shareID,
		Detail: "q=" + q +
			" results=" + itoa(len(res.Results)) +
			" truncated=" + boolText(res.Truncated) +
			" scanned=" + itoa(res.Scanned) +
			" ms=" + itoa64(time.Since(start).Milliseconds()),
		IP:      clientIP(r),
		Success: true,
	})
	writeJSON(w, http.StatusOK, res)
}

// boolText 布尔 → 审计 detail 字符串。
func boolText(b bool) string {
	if b {
		return "true"
	}
	return "false"
}
