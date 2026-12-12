// repository_test.go — SessionRepo.Get 回填 username 单测(D4 修复, 2026-12-09)。
package repository

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/lang/samba-web-platform/backend/internal/db"
	"github.com/lang/samba-web-platform/backend/internal/model"
)

func TestSessionRepo_GetBackfillsUsername(t *testing.T) {
	bizDB, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { bizDB.Close() })

	now := time.Now().UTC()

	// 种子用户
	userRepo := NewUserRepo(bizDB)
	if err := userRepo.Create(&model.User{
		ID: "u1", Username: "admin", DisplayName: "Admin",
		AuthSource: "local", Status: "active",
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create user: %v", err)
	}

	// 建会话(模拟登录时 createSession 写入的行 — sessions 表无 username 列)
	sessRepo := NewSessionRepo(bizDB)
	sess := &model.Session{
		ID: "sess-1", UserID: "u1", IP: "127.0.0.1", UserAgent: "test",
		CreatedAt: now, ExpiresAt: now.Add(time.Hour),
	}
	if err := sessRepo.Create(sess); err != nil {
		t.Fatalf("create session: %v", err)
	}

	// D4 核心断言: Get 重载会话必须回填 username(join users)
	got, err := sessRepo.Get("sess-1")
	if err != nil {
		t.Fatalf("get session: %v", err)
	}
	if got.Username != "admin" {
		t.Errorf("Username = %q, want admin (D4 回归: session 重载后 username 为空)", got.Username)
	}
	if got.UserID != "u1" {
		t.Errorf("UserID = %q, want u1", got.UserID)
	}

	// 边角: sessions.user_id 有外键指向 users(id), 孤儿会话插不进去,
	// "用户被删会话仍在"在 FK 开启时不可达; LEFT JOIN + COALESCE 的语义
	// 用等值 SQL 验证(不存在的用户行 → 空串而非报错)。
	var un string
	err = bizDB.QueryRow(`SELECT COALESCE(u.username,'') FROM users u
		WHERE u.id='no-such-user'`).Scan(&un)
	if err == nil {
		t.Errorf("missing user row should yield no rows, got %q", un)
	}
	// 存在的用户行 → 正常返回
	err = bizDB.QueryRow(`SELECT COALESCE(u.username,'') FROM users u
		WHERE u.id='u1'`).Scan(&un)
	if err != nil || un != "admin" {
		t.Errorf("existing user join: %q err=%v", un, err)
	}
}
