// files_test.go — FileService 单元测试(阶段 2a 只读)。
package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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

// TestFileService_ListDirModTime 验证目录/符号链接 ModTime 缺失语义(2026-12-22 修复):
//   - 目录/符号链接: ListDir 跳过 e.Info()(省 CIFS N+1) → ModTime=nil → JSON null
//   - 普通文件: 填真实 mtime + Size(不回归)
//   - 序列化结果绝不出现零时间 0001-01-01T00:00:00Z(前端会格式化成 1/01/01 08:05)
// JSON 断言用 *string 解析(null→nil), 与后端/容器时区无关; 零时间用原文 Contains 兜底。
func TestFileService_ListDirModTime(t *testing.T) {
	root := t.TempDir()
	// 普通文件: 设成已知固定 mtime
	filePath := filepath.Join(root, "real.txt")
	if err := os.WriteFile(filePath, []byte("hello"), 0644); err != nil {
		t.Fatalf("write file: %v", err)
	}
	fixed := time.Date(2026, 12, 22, 10, 30, 0, 0, time.UTC)
	if err := os.Chtimes(filePath, fixed, fixed); err != nil {
		t.Fatalf("chtimes: %v", err)
	}
	// 目录 + 符号链接(两者 ModTime 都应为 nil)
	if err := os.MkdirAll(filepath.Join(root, "adir"), 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.Symlink(filePath, filepath.Join(root, "alink")); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	shareRepo := &mockShareRepo{shares: map[string]*model.Share{
		"testshare": {ShareID: "testshare", Name: "T", MountPoint: root, Status: "active"},
	}}
	accessRepo := &mockAccessRepo{access: map[string][]model.ShareAccess{
		"user1": {{UserID: "user1", ShareID: "testshare", CanRead: true, CanWrite: false}},
	}}
	svc := NewFileService(&ShareRepoAdapter{Repo: shareRepo}, &AccessRepoAdapter{Resolver: accessRepo}, nil)

	listing, err := svc.ListDir("user1", "testshare", "")
	if err != nil {
		t.Fatalf("ListDir failed: %v", err)
	}

	var dirE, fileE, linkE *FileEntry
	for i := range listing.Entries {
		e := &listing.Entries[i]
		switch e.Name {
		case "adir":
			dirE = e
		case "real.txt":
			fileE = e
		case "alink":
			linkE = e
		}
	}
	if dirE == nil || fileE == nil || linkE == nil {
		t.Fatalf("fixtures missing: dir=%v file=%v link=%v", dirE != nil, fileE != nil, linkE != nil)
	}

	// 目录 ModTime 必须 nil(序列化为 null, 非零时间)
	if dirE.ModTime != nil {
		t.Errorf("dir ModTime = %v, want nil (→ JSON null)", dirE.ModTime)
	}
	// 符号链接 ModTime 必须 nil(同样跳过 Info)
	if linkE.ModTime != nil {
		t.Errorf("symlink ModTime = %v, want nil (→ JSON null)", linkE.ModTime)
	}
	// 普通文件 ModTime 必须是真实固定时间(Equal 比较时刻, 与时区无关)
	if fileE.ModTime == nil {
		t.Errorf("file ModTime = nil, want real mtime %v", fixed)
	} else if !fileE.ModTime.Equal(fixed) {
		t.Errorf("file ModTime = %v, want %v", fileE.ModTime, fixed)
	}
	// 普通文件 Size 不回归(=5)
	if fileE.Size != 5 {
		t.Errorf("file Size = %d, want 5", fileE.Size)
	}

	// JSON 序列化验证
	b, err := json.Marshal(listing)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	s := string(b)
	// 零时间绝不允许出现
	if strings.Contains(s, "0001-01-01") {
		t.Errorf("JSON contains zero time 0001-01-01: %s", s)
	}
	// 解析回结构(*string: JSON null→nil, 字符串→非 nil), 逐条目验证
	var parsed struct {
		Entries []struct {
			Name    string  `json:"name"`
			ModTime *string `json:"mod_time"`
			IsDir   bool    `json:"is_dir"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(b, &parsed); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	for _, e := range parsed.Entries {
		switch e.Name {
		case "adir", "alink":
			if e.ModTime != nil {
				t.Errorf("%s mod_time = %q, want null", e.Name, *e.ModTime)
			}
		case "real.txt":
			if e.ModTime == nil {
				t.Errorf("real.txt mod_time = null, want real time")
			} else if strings.HasPrefix(*e.ModTime, "0001") || strings.HasPrefix(*e.ModTime, "1970") {
				t.Errorf("real.txt mod_time = %q, looks like zero/epoch date", *e.ModTime)
			}
		}
	}
}

// Ensure time import used
var _ = time.Now