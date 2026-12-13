// Package util 跨层共用的极小工具集。
//
// 存在理由: b2i/fmtTime/parseTime 此前在 service/repository/audit 各写一份,
// 三份实现语义必须逐字节一致(DB 存 RFC3339Nano UTC + INTEGER 0/1),
// 任何一份漂移都会造成时间解析或布尔落库的隐性 bug — 统一到这里, 只留一份。
package util

import "time"

// B2I 布尔 → SQLite INTEGER(0/1)。
func B2I(b bool) int {
	if b {
		return 1
	}
	return 0
}

// FmtTime 时间 → RFC3339Nano UTC(全库统一的时间序列化格式)。
func FmtTime(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

// ParseTime RFC3339Nano → 时间; 解析失败返回零值(调用方自行判零值兜底)。
func ParseTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}
	}
	return t
}
