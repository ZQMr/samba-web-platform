// Package db 负责数据库打开与 migration。
// 仅使用 ANSI SQL 子集, 保证可平迁 PostgreSQL。
package db

import (
	"database/sql"
	"embed"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	_ "github.com/mattn/go-sqlite3"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

// Open 打开业务库并执行 migration。
func Open(path string) (*sql.DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return nil, fmt.Errorf("create db dir: %w", err)
	}
	dsn := path + "?_journal_mode=WAL&_busy_timeout=5000&_foreign_keys=on"
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // sqlite 写单连接; PG 迁移时调大
	if err := db.Ping(); err != nil {
		return nil, fmt.Errorf("ping db: %w", err)
	}
	if err := migrate(db, "001"); err != nil {
		return nil, err
	}
	// 003_uploads.sql 也是业务库的表(阶段3), 001 前缀过滤不到它, 显式补跑
	if err := migrate(db, "003"); err != nil {
		return nil, err
	}
	// 004_rbac.sql RBAC 表(2026-12-11): roles/role_share_access/user_roles, 同样显式补跑
	if err := migrate(db, "004"); err != nil {
		return nil, err
	}
	// 005_path_acl.sql 目录级路径 ACL(2026-12-11): role_share_access.allowed_path
	if err := migrate(db, "005"); err != nil {
		return nil, err
	}
	// 006_trash.sql 回收站(Soft Delete, 2026-12-12): trash_items
	if err := migrate(db, "006"); err != nil {
		return nil, err
	}
	// 007_transfer.sql 跨目录/跨共享移动与复制(2026-12-16): transfer_tasks
	if err := migrate(db, "007"); err != nil {
		return nil, err
	}
	// 008_playback_progress.sql 网页播放进度记忆/断点续播(2026-12-16): playback_progress
	if err := migrate(db, "008"); err != nil {
		return nil, err
	}
	// 009_storage_pool.sql 容量统计存储池分组键(2026-12-21): shares.storage_pool
	// ⚠ 本函数是按前缀白名单逐个显式补跑的 — 新增 migration 必须在这里登记,
	//   否则文件躺在 embed 里也永远不会执行(2026-12-21 实锤翻车一次)。
	if err := migrate(db, "009"); err != nil {
		return nil, err
	}
	// 010_storage_pool_seed.sql 同池分组键种子(2026-12-21): 只填 storage_pool=''
	// 的内置测试共享行, 已有值不覆盖(生产环境人工键优先)。
	if err := migrate(db, "010"); err != nil {
		return nil, err
	}
	// 011_upload_overwrite.sql 显式覆盖上传(2026-12-21): uploads.overwrite 标志列。
	// ⚠ 同样必须在此登记 — 白名单机制, 漏登记 = 文件躺在 embed 里永远不执行。
	if err := migrate(db, "011"); err != nil {
		return nil, err
	}
	return db, nil
}

// OpenAudit 打开独立审计库(与业务库物理分离)。
func OpenAudit(path string) (*sql.DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return nil, fmt.Errorf("create audit db dir: %w", err)
	}
	dsn := path + "?_journal_mode=WAL&_busy_timeout=5000"
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		return nil, fmt.Errorf("ping audit db: %w", err)
	}
	if err := migrate(db, "002"); err != nil {
		return nil, err
	}
	return db, nil
}

// migrate 按文件名顺序执行尚未记录的 migration。
// 记录表 schema_migrations 存于各库自身。
// 注意: 两个库(业务/审计)共用同一套 migration 文件, 但各自只执行"自己关心的"那些 —
// 业务库执行 001_*, 审计库执行 002_*; 通过 prefix 参数过滤, 避免重复执行冲突。
func migrate(db *sql.DB, prefix string) error {
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (
		name TEXT PRIMARY KEY, applied_at TEXT NOT NULL)`); err != nil {
		return err
	}
	entries, err := migrationFS.ReadDir("migrations")
	if err != nil {
		return fmt.Errorf("read migrations dir: %w", err)
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") && strings.HasPrefix(e.Name(), prefix) {
			names = append(names, "migrations/"+e.Name())
		}
	}
	sort.Strings(names)
	for _, fullName := range names {
		baseName := filepath.Base(fullName) // 记录表里存 base name, 查询/插入必须一致
		var cnt int
		if err := db.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE name=?`, baseName).Scan(&cnt); err != nil {
			return err
		}
		if cnt > 0 {
			continue
		}
		data, err := migrationFS.ReadFile(fullName)
		if err != nil {
			return err
		}
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(string(data)); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %s: %w", fullName, err)
		}
		if _, err := tx.Exec(`INSERT INTO schema_migrations(name, applied_at) VALUES(?, datetime('now'))`, baseName); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}