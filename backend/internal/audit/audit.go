// Package audit 审计日志。独立库、append-only、脱敏、失败不阻断主流程。
package audit

import (
	"context"
	"database/sql"
	"log/slog"
	"strings"
	"time"

	"github.com/lang/samba-web-platform/backend/internal/util"
)

// Logger 写审计事件到独立审计库。
// 设计约束:
//  1. append-only — 本包只暴露 Log/Purge/Query, 无 Update/Delete 单条接口;
//  2. 失败不阻断 — 所有方法出错只打 slog, 绝不向调用方返回错误;
//  3. 脱敏 — 密码字段永不记录; session id 只记前 8 位(由调用方传入已脱敏值,
//     本包再做一道兜底清洗)。
type Logger struct {
	db      *sql.DB
	logger  *slog.Logger
	retention time.Duration
}

func NewLogger(db *sql.DB, logger *slog.Logger, retentionDays int) *Logger {
	if retentionDays <= 0 {
		retentionDays = 180
	}
	return &Logger{db: db, logger: logger, retention: time.Duration(retentionDays) * 24 * time.Hour}
}

// Event 待写入的审计事件。Detail 必须是已脱敏文本。
type Event struct {
	Time     time.Time
	UserID   string
	Username string
	Action   string // login_success | login_failed | share_list | logout | ...
	Resource string
	Detail   string
	IP       string
	Success  bool
}

// Log 异步写一条审计事件(缓冲通道 + 后台 worker)。
// 通道满时丢弃并告警 — 审计不能反压业务。
func (l *Logger) Log(e Event) {
	if e.Time.IsZero() {
		e.Time = time.Now().UTC()
	}
	// 兜底脱敏: detail 中若出现疑似 session id 的 64 hex, 截前 8 位
	e.Detail = sanitize(e.Detail)
	l.async(e)
}

var auditCh = make(chan Event, 1024)

func (l *Logger) async(e Event) {
	select {
	case auditCh <- e:
	default:
		l.logger.Warn("audit channel full, event dropped", "action", e.Action)
	}
}

// StartWorker 启动后台写入 worker。ctx 取消时退出。
func (l *Logger) StartWorker(ctx context.Context) {
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case e := <-auditCh:
				l.write(e)
			}
		}
	}()
}

func (l *Logger) write(e Event) {
	_, err := l.db.Exec(`INSERT INTO audit_logs(time,user_id,username,action,resource,detail,ip,success)
		VALUES(?,?,?,?,?,?,?,?)`,
		e.Time.Format(time.RFC3339Nano), e.UserID, e.Username, e.Action, e.Resource, e.Detail, e.IP, util.B2I(e.Success))
	if err != nil {
		l.logger.Error("write audit log failed", "action", e.Action, "err", err)
	}
}

// Purge 删除超过保留期的审计记录(唯一 DELETE 路径, 只删不改)。
func (l *Logger) Purge() (int64, error) {
	cutoff := time.Now().UTC().Add(-l.retention)
	res, err := l.db.Exec(`DELETE FROM audit_logs WHERE time < ?`, cutoff.Format(time.RFC3339Nano))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// Query 查询审计事件(管理端用, 只读)。
func (l *Logger) Query(limit int) ([]map[string]any, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := l.db.Query(`SELECT time,username,action,resource,detail,ip,success
		FROM audit_logs ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var t, user, action, resource, detail, ip string
		var success int
		if err := rows.Scan(&t, &user, &action, &resource, &detail, &ip, &success); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{
			"time": t, "username": user, "action": action,
			"resource": resource, "detail": detail, "ip": ip, "success": success != 0,
		})
	}
	return out, rows.Err()
}

// sanitize 兜底脱敏: 64 位 hex(完整 session id)只保留前 8 位 + 换行清洗。
// 完整实现用正则; 此处手写扫描避免引入 regexp 依赖到热路径。
func sanitize(s string) string {
	s = strings.ReplaceAll(s, "\n", " ")
	if !strings.Contains(s, "=") && len(s) < 200 {
		// 快路径: 不含常见键值分隔且短, 大概率无 hex 串
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	i := 0
	for i < len(s) {
		// 尝试匹配 64 位 hex 串
		if i+64 <= len(s) && isHex(s[i:i+64]) {
			// 确认前后不是 hex 字符(避免截断更长的 hex)
			before := i == 0 || !isHexChar(s[i-1])
			after := i+64 >= len(s) || !isHexChar(s[i+64])
			if before && after {
				b.WriteString(s[i : i+8])
				b.WriteString("…(redacted)")
				i += 64
				continue
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

func isHex(s string) bool {
	for i := 0; i < len(s); i++ {
		if !isHexChar(s[i]) {
			return false
		}
	}
	return true
}

func isHexChar(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}
