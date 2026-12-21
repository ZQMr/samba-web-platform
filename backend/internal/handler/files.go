// files.go — 文件浏览与下载 HTTP handler(阶段 2a: 只读)。
package handler

import (
	"errors"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"time"

	"github.com/lang/samba-web-platform/backend/internal/audit"
	"github.com/lang/samba-web-platform/backend/internal/fsafe"
	"github.com/lang/samba-web-platform/backend/internal/middleware"
	"github.com/lang/samba-web-platform/backend/internal/model"
	"github.com/lang/samba-web-platform/backend/internal/service"
	"github.com/lang/samba-web-platform/backend/internal/streamaudit"
)

// files 处理 GET /api/shares/{id}/files?path=...
// 返回目录列表(JSON)。
func (a *API) files(w http.ResponseWriter, r *http.Request) {
	sess, _ := middleware.SessionUser(r.Context())
	shareID := r.PathValue("id")
	if shareID == "" {
		writeErr(w, http.StatusBadRequest, "share id required")
		return
	}

	userPath := r.URL.Query().Get("path")
	// URL 解码由 net/http 自动处理, 这里拿到的是已解码的路径

	listing, err := a.Files.ListDir(sess.UserID, shareID, userPath)
	if err != nil {
		a.handleFileError(w, r, sess.UserID, shareID, userPath, "browse", err)
		return
	}

	// 审计: browse 事件
	a.Audit.Log(audit.Event{
		UserID:   sess.UserID,
		Username: sess.Username,
		Action:   "browse",
		Resource: shareID,
		Detail:   "path=" + userPath + " entries=" + itoa(len(listing.Entries)),
		IP:       clientIP(r),
		Success:  true,
	})

	writeJSON(w, http.StatusOK, listing)
}

// download 处理 GET /api/shares/{id}/download?path=...
// 鉴权通过后返回 X-Accel-Redirect header, 由 Nginx internal location 发文件。
// Range 请求由 Nginx 自动处理(应用层不用管)。
//
// 鉴权双通道(2026-12-11 新增 stream token):
//   1. Session/Cookie — 浏览器正常下载, 手动解析 cookie 校验会话;
//   2. URL token — 本地播放器(M3U)场景, 无 Cookie; token 由
//      /api/shares/{id}/stream-token 签发(HMAC+2h 时效+绑定 share/path)。
// 本路由挂在公开区(不过会话中间件), 鉴权在此函数内完成。
// 带过期 cookie 的请求直接 401, 不静默降级到 token 通道。
//
// 安全不变量:
//   - token 通道只信 token payload 里的 path, 绝不读 URL 的 path 参数
//     (防"合法 token + 篡改 path"越权到其他文件);
//   - token 通道解析仍完整走 fsafe.ResolvePath(经 ResolveDownloadToken);
//   - 两种通道最终都走同一套 X-Accel-Redirect 发文件。
//
// 契约: Content-Disposition 由本 handler 唯一发出(Nginx 不加, 铁律3);
// 审计动作按模式区分(2026-12-21):
//   - Session 通道 + mode=stream(网页 <video>/<audio> 播放) → inline + stream_play;
//   - Session 通道默认/其他(真正下载) → attachment + download;
//   - token 通道(本地播放器 M3U) → attachment + stream_download(呈现头不变)。
// 流媒体动作(stream_play/stream_download)经 streamaudit.Throttle 时间窗节流:
// 同一 user+share+path+action 窗口内重复 Range 请求只记一条审计;
// 真正下载(download)永不节流, 每次点击独立记录。
// 鉴权失败一律 401 文案统一, 文件类错误走 handleFileError 不落 500。
// 回归覆盖: 组2a(Session 通道) + 组4(token 通道), 改鉴权分支两组都跑。
// 权威定义(token 格式/密钥/TTL)在 streamtoken.go, 本文件只引用。
func (a *API) download(w http.ResponseWriter, r *http.Request) {
	shareID := r.PathValue("id")
	if shareID == "" {
		writeErr(w, http.StatusBadRequest, "share id required")
		return
	}

	// ---- 鉴权: Session 优先, 其次 stream token ----
	// 注: 本路由挂在公开区(不过会话中间件), 因此这里手动解析 cookie。
	// 有 cookie 且会话有效 → 用户通道; 完全没带 cookie → token 通道;
	// 带过期 cookie → 直接 401(不静默降级到 token, 防"过期会话+任意token"
	// 的混淆路径)。
	var (
		sess     *model.Session
		userPath string
		tokPath  string
		byToken  bool
	)
	if cookie, err := r.Cookie(a.Cfg.Auth.CookieName); err == nil && cookie.Value != "" {
		s, verr := a.Sessions.Validate(cookie.Value)
		if verr != nil {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		sess = s
		userPath = r.URL.Query().Get("path")
	} else {
		// 无 cookie → token 通道。token 必须存在且有效。
		tok := r.URL.Query().Get("token")
		if tok == "" {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		p, verr := verifyStreamToken(a.StreamSec, tok, shareID)
		if verr != nil {
			// token 无效/过期/绑定不符 — 统一 401, 不泄露具体原因
			a.Logger.Warn("stream token rejected", "share", shareID, "remote", clientIP(r))
			writeErr(w, http.StatusUnauthorized, "invalid or expired stream token")
			return
		}
		tokPath = p
		byToken = true
		userPath = p
	}

	// ---- 解析路径 + 权限校验 ----
	// token 通道: 用 token 签发时绑定的 path(不信任 URL 里的 path 参数,
	// 防"合法 token + 篡改 path"越权); 权限校验在签发时已做过(见 streamToken),
	// 这里走 ResolveDownloadToken — 跳过用户级 CanRead 但保留 fsafe 防穿越
	// + 存在性 + 临时文件 + 上传中全部拦截。
	var share *model.Share
	var absPath string
	var err error
	if byToken {
		share, absPath, err = a.Files.ResolveDownloadToken(shareID, tokPath)
	} else {
		share, absPath, err = a.Files.ResolveDownload(sess.UserID, shareID, userPath)
	}
	if err != nil {
		uid := ""
		if sess != nil {
			uid = sess.UserID
		}
		a.handleFileError(w, r, uid, shareID, userPath, "download", err)
		return
	}

	// 构造 X-Accel-Redirect 路径
	// 契约: /internal-download/{share-id}/{rel-path}
	// Nginx 侧 alias /mnt/shares/ 会把 /internal-download/testpub/foo.txt
	// 映射到 /mnt/shares/testpub/foo.txt
	relPath := strings.TrimPrefix(absPath, share.MountPoint)
	relPath = strings.TrimPrefix(relPath, "/")
	if relPath == "" {
		writeErr(w, http.StatusBadRequest, "cannot download share root")
		return
	}

	// URL 编码路径中的特殊字符(空格、中文等)
	encodedRel := url.PathEscape(relPath)
	accelPath := "/internal-download/" + shareID + "/" + encodedRel

	// ---- 呈现模式: 网页播放(mode=stream) vs 真正下载(默认) ----
	// mode=stream 仅对 Session 通道有意义(PreviewModal 给 <video>/<audio> 的
	// src 附加该参数); token 通道不读 URL 附加参数(安全不变量: 只信 payload),
	// 呈现头保持 attachment、动作保持 stream_download, 完全不变。
	streamMode := !byToken && r.URL.Query().Get("mode") == "stream"

	// 设置 X-Accel-Redirect header
	w.Header().Set("X-Accel-Redirect", accelPath)
	w.Header().Set("X-Accel-Buffering", "no") // 禁缓冲, 让 Nginx 流式发送
	w.Header().Set("Content-Type", "application/octet-stream")
	// Content-Disposition: 真正下载=attachment; 网页播放(mode=stream)=inline
	// (2026-12-21 审计语义区分轮)。
	// 修复(2026-12-09 问题一): 中文文件名必须带 filename*=UTF-8''(RFC 5987),
	// 否则浏览器按 ASCII 解析乱码。Nginx 侧重复 add_header 已删(双 Content-Disposition
	// 是 ERR_RESPONSE_HEADERS_MULTIPLE_CONTENT_DISPOSITION 根因), 本 header 是唯一来源。
	baseName := path.Base(relPath)
	asciiName := make([]rune, 0, len(baseName))
	for _, r := range baseName {
		if r >= 0x20 && r <= 0x7e && r != '"' && r != '\\' {
			asciiName = append(asciiName, r)
		} else {
			asciiName = append(asciiName, '_')
		}
	}
	dispType := "attachment"
	if streamMode {
		dispType = "inline"
	}
	w.Header().Set("Content-Disposition",
		dispType+`; filename="`+string(asciiName)+`"; filename*=UTF-8''`+url.PathEscape(baseName))

	// 审计: Session 通道 download/stream_play, token 通道 stream_download。
	// 流媒体动作按时间窗去重(2026-12-21): 浏览器播放/拖动的连续 Range 请求
	// 在同一 user+share+path+action 窗口内只记一条, 不再每请求刷一行;
	// 真正下载(download)永不节流, 每次点击独立记录。
	// 节流状态在内存(streamaudit.Throttle), 重启丢失可接受, 不给审计库施压;
	// 失败事件(handleFileError 的 *_failed)不走节流, 照旧记录。
	// 审计 detail 只含 path/size, 任何通道的凭据参数都不会进入审计。
	size := int64(0)
	if info, err := os.Stat(absPath); err == nil {
		size = info.Size()
	}
	auditUser, auditName := "", ""
	if sess != nil {
		auditUser, auditName = sess.UserID, sess.Username
	}
	auditAction := "download"
	if byToken {
		auditAction = "stream_download"
	} else if streamMode {
		auditAction = "stream_play"
	}
	shouldLog := auditAction == "download"
	if !shouldLog {
		th := a.StreamAudit
		if th == nil {
			th = streamaudit.Fallback() // 未接线兜底, 防 nil panic
		}
		key := "T|" + shareID + "|" + userPath + "|" + auditAction
		if !byToken {
			key = "U|" + auditUser + "|" + shareID + "|" + userPath + "|" + auditAction
		}
		shouldLog = th.Allow(key, time.Now())
	}
	if shouldLog {
		a.Audit.Log(audit.Event{
			UserID:   auditUser,
			Username: auditName,
			Action:   auditAction,
			Resource: shareID,
			Detail:   "path=" + userPath + " size=" + itoa64(size),
			IP:       clientIP(r),
			Success:  true,
		})
	}

	// 空 body, Nginx 接管发文件
	w.WriteHeader(http.StatusOK)
}

// handleFileError 统一处理文件操作错误: 映射 HTTP 状态码 + 审计失败事件。
func (a *API) handleFileError(w http.ResponseWriter, r *http.Request, userID, shareID, userPath, action string, err error) {
	status := http.StatusInternalServerError
	msg := "internal error"

	switch {
	case errors.Is(err, service.ErrForbidden):
		status = http.StatusForbidden
		msg = "access denied to this share"
	case errors.Is(err, fsafe.ErrOutsideACL):
		// 目录级 ACL(2026-12-11): 路径落在授权子树之外 → 403。
		// 文案与共享级拒绝区分, 前端可提示"不在授权目录内"。
		status = http.StatusForbidden
		msg = "access denied: path outside allowed directory"
	case errors.Is(err, service.ErrNotFound):
		status = http.StatusNotFound
		msg = "file or directory not found"
	case errors.Is(err, service.ErrPermission):
		// 修复(2026-12-09 幽灵目录500): 底层 CIFS/SMB 权限拒绝(EACCES/EPERM) → 403。
		// 与 writes.go/uploads.go 写路径映射对齐, 浏览/下载不再落 500。
		status = http.StatusForbidden
		msg = "permission denied: no read permission on this share"
	case errors.Is(err, service.ErrIsDir):
		status = http.StatusBadRequest
		msg = "path is a directory"
	case errors.Is(err, fsafe.ErrPathEscape):
		status = http.StatusForbidden
		msg = "path traversal detected"
	case errors.Is(err, service.ErrUploadInProgress):
		// D1 修复(2026-12-09): 活跃上传中的路径下载 → 409(与 uploads.go/writes.go 文案一致)。
		// 此前该错误落 default → 500, 属错误映射缺口(README 债务 D1)。
		status = http.StatusConflict
		msg = "upload in progress on this path"
	case errors.Is(err, service.ErrTmpFile):
		// D2 修复(2026-12-09): ..swp-tmp- 前缀的合并临时文件 → 404。
		// 语义与浏览过滤一致(用户永远看不到上传中间态), 不泄露"文件存在"。
		status = http.StatusNotFound
		msg = "file or directory not found"
	}

	// 审计: 失败事件
	a.Audit.Log(audit.Event{
		UserID:   userID,
		Username: "", // 失败时可能没有完整用户信息
		Action:   action + "_failed",
		Resource: shareID,
		Detail:   "path=" + userPath + " err=" + err.Error(),
		IP:       clientIP(r),
		Success:  false,
	})

	a.Logger.Warn("file operation failed", "action", action, "share", shareID, "path", userPath, "err", err)
	writeErr(w, status, msg)
}

// itoa64 格式化 int64 为字符串(避免 strconv 依赖)。
func itoa64(n int64) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}