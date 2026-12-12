// files_test.go — FileService 单元测试(阶段 2a 只读)。
package service

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lang/samba-web-platform/backend/internal/model"
)

// mockShareRepo 模拟 ShareRepo。
type mockShareRepo struct {
	shares map[string]*model.Share
}

func (m *mockShareRepo) ListActive() ([]model.Share, error) {
	var out []model.Share
	for _, s := range m.shares {
		out = append(out, *s)
	}
	return out, nil
}

// GetByID 2026-12-09 review 修复: ShareRepoAdapter 改走单条查询, mock 同步跟上。
func (m *mockShareRepo) GetByID(shareID string) (*model.Share, error) {
	if s, ok := m.shares[shareID]; ok {
		cp := *s
		return &cp, nil
	}
	return nil, fmt.Errorf("share not found: %s", shareID)
}

// mockAccessRepo 模拟 AccessRepo。
type mockAccessRepo struct {
	access map[string][]model.ShareAccess // userID -> access list
}

func (m *mockAccessRepo) ListByUser(userID string) ([]model.ShareAccess, error) {
	return m.access[userID], nil
}

// ResolveUserAccess 让 mockAccessRepo 直接实现 RBACResolver 接口
// (RBAC 改造后 AccessRepoAdapter.Resolver 的唯一契约, 测试无需真 DB)。
// 目录级 ACL(2026-12-11): ShareAccess 无 AllowedPath 字段 → 按整盘语义,
// userPath 不参与判定(路径级行为由 rbacserv_test/acl_test 用真 DB 覆盖)。
func (m *mockAccessRepo) ResolveUserAccess(userID, shareID, userPath string) (bool, bool, error) {
	for _, a := range m.access[userID] {
		if a.ShareID == shareID {
			return a.CanRead, a.CanWrite, nil
		}
	}
	return false, false, nil
}

func TestFileService_ListDir(t *testing.T) {
	// 建临时目录模拟共享
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "file1.txt"), []byte("hello"), 0644)
	os.WriteFile(filepath.Join(root, "file2.log"), []byte("world"), 0644)
	os.MkdirAll(filepath.Join(root, "subdir"), 0755)
	os.WriteFile(filepath.Join(root, "subdir", "inner.txt"), []byte("inner"), 0644)

	shareRepo := &mockShareRepo{
		shares: map[string]*model.Share{
			"testshare": {
				ShareID:    "testshare",
				Name:       "Test Share",
				MountPoint: root,
				Status:     "active",
			},
		},
	}
	accessRepo := &mockAccessRepo{
		access: map[string][]model.ShareAccess{
			"user1": {{UserID: "user1", ShareID: "testshare", CanRead: true, CanWrite: false}},
		},
	}

	srAdapter := &ShareRepoAdapter{Repo: shareRepo}
	arAdapter := &AccessRepoAdapter{Resolver: accessRepo}
	svc := NewFileService(srAdapter, arAdapter, nil)

	t.Run("list root directory", func(t *testing.T) {
		listing, err := svc.ListDir("user1", "testshare", "")
		if err != nil {
			t.Fatalf("ListDir failed: %v", err)
		}
		if listing.ShareID != "testshare" {
			t.Errorf("ShareID = %q, want testshare", listing.ShareID)
		}
		if len(listing.Entries) != 3 { // file1.txt, file2.log, subdir
			t.Errorf("got %d entries, want 3", len(listing.Entries))
		}
		// 验证目录优先排序
		if !listing.Entries[0].IsDir {
			t.Error("first entry should be directory")
		}
	})

	t.Run("list subdirectory", func(t *testing.T) {
		listing, err := svc.ListDir("user1", "testshare", "subdir")
		if err != nil {
			t.Fatalf("ListDir failed: %v", err)
		}
		if len(listing.Entries) != 1 {
			t.Errorf("got %d entries, want 1", len(listing.Entries))
		}
		if listing.Entries[0].Name != "inner.txt" {
			t.Errorf("name = %q, want inner.txt", listing.Entries[0].Name)
		}
	})

	t.Run("forbidden share", func(t *testing.T) {
		_, err := svc.ListDir("user2", "testshare", "")
		if err != ErrForbidden {
			t.Errorf("expected ErrForbidden, got %v", err)
		}
	})

	t.Run("path traversal rejected", func(t *testing.T) {
		_, err := svc.ListDir("user1", "testshare", "../../etc")
		if err == nil {
			t.Error("path traversal should be rejected")
		}
	})

	t.Run("nonexistent directory", func(t *testing.T) {
		_, err := svc.ListDir("user1", "testshare", "no-such-dir")
		if err != ErrNotFound {
			t.Errorf("expected ErrNotFound, got %v", err)
		}
	})
}

func TestFileService_ResolveDownload(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "download.txt"), []byte("content"), 0644)
	os.MkdirAll(filepath.Join(root, "dir"), 0755)

	shareRepo := &mockShareRepo{
		shares: map[string]*model.Share{
			"testshare": {
				ShareID:    "testshare",
				MountPoint: root,
				Status:     "active",
			},
		},
	}
	accessRepo := &mockAccessRepo{
		access: map[string][]model.ShareAccess{
			"user1": {{UserID: "user1", ShareID: "testshare", CanRead: true}},
		},
	}

	srAdapter := &ShareRepoAdapter{Repo: shareRepo}
	arAdapter := &AccessRepoAdapter{Resolver: accessRepo}
	svc := NewFileService(srAdapter, arAdapter, nil)

	t.Run("resolve valid file", func(t *testing.T) {
		share, absPath, err := svc.ResolveDownload("user1", "testshare", "download.txt")
		if err != nil {
			t.Fatalf("ResolveDownload failed: %v", err)
		}
		if share.ShareID != "testshare" {
			t.Errorf("ShareID = %q", share.ShareID)
		}
		if filepath.Base(absPath) != "download.txt" {
			t.Errorf("absPath = %q", absPath)
		}
	})

	t.Run("directory rejected", func(t *testing.T) {
		_, _, err := svc.ResolveDownload("user1", "testshare", "dir")
		if err != ErrIsDir {
			t.Errorf("expected ErrIsDir, got %v", err)
		}
	})

	t.Run("nonexistent file", func(t *testing.T) {
		_, _, err := svc.ResolveDownload("user1", "testshare", "no-such.txt")
		if err != ErrNotFound {
			t.Errorf("expected ErrNotFound, got %v", err)
		}
	})

	t.Run("forbidden", func(t *testing.T) {
		_, _, err := svc.ResolveDownload("user2", "testshare", "download.txt")
		if err != ErrForbidden {
			t.Errorf("expected ErrForbidden, got %v", err)
		}
	})

	// D1 修复单测(2026-12-09): 活跃上传中的路径 → ErrUploadInProgress(handler 映射 409)
	t.Run("active upload in progress", func(t *testing.T) {
		svc.SetUploadGuard(func(shareID, userPath string) bool {
			return userPath == "download.txt"
		})
		_, _, err := svc.ResolveDownload("user1", "testshare", "download.txt")
		if !errors.Is(err, ErrUploadInProgress) {
			t.Errorf("expected ErrUploadInProgress, got %v", err)
		}
		// 非上传中路径不受影响
		if _, _, err := svc.ResolveDownload("user1", "testshare", "no-such.txt"); !errors.Is(err, ErrNotFound) {
			t.Errorf("unrelated path should still be ErrNotFound, got %v", err)
		}
		svc.SetUploadGuard(nil)
	})

	// D2 修复单测(2026-12-09): ..swp-tmp- 合并临时文件不可下载 → ErrTmpFile(handler 映射 404)。
	// 注意: 根级 "..swp-tmp-x" 会被 fsafe 当 ".." 组件直接 403(更早的防线),
	// 本用例覆盖的是 fsafe 放行后 service 层的第二道防线(子目录内临时名)。
	t.Run("tmp file prefix rejected", func(t *testing.T) {
		os.MkdirAll(filepath.Join(root, "sub"), 0755)
		os.WriteFile(filepath.Join(root, "sub", "..swp-tmp-ffff0000"), []byte("x"), 0644)
		_, _, err := svc.ResolveDownload("user1", "testshare", "sub/..swp-tmp-ffff0000")
		if !errors.Is(err, ErrTmpFile) {
			t.Errorf("expected ErrTmpFile for nested tmp file, got %v", err)
		}
		// 正常文件不受影响
		if _, _, err := svc.ResolveDownload("user1", "testshare", "download.txt"); err != nil {
			t.Errorf("normal file should download fine: %v", err)
		}
	})
}

// Ensure time import used
var _ = time.Now