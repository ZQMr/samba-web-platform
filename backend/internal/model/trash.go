// Package model — 回收站模型(Soft Delete, 2026-12-12)。
package model

import "time"

// TrashItem 回收站条目(trash_items 表行)。
// DeletedByUserID 不出现在 API JSON(service 层单独定义输出结构),
// 此结构仅供 service/repository 内部使用。
type TrashItem struct {
	ID              string    `json:"id"`
	ShareID         string    `json:"share_id"`
	OriginalPath    string    `json:"original_path"`
	TrashRel        string    `json:"-"` // .trash/ 内相对名, 绝不外泄
	DeletedByUserID string    `json:"-"`
	DeletedAt       time.Time `json:"deleted_at"`
	Size            int64     `json:"size"`
	IsDir           bool      `json:"is_dir"`
}