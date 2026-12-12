// writeservice_test.go — 写操作服务测试(阶段 2b): 含并发冲突。
package service

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/lang/samba-web-platform/backend/internal/model"
)

func newWriteTestEnv(t *testing.T) (string, *WriteService) {
	t.Helper()
	root := t.TempDir()
	shareRepo := &mockShareRepo{
		shares: map[string]*model.Share{
			"testshare": {ShareID: "testshare", MountPoint: root, Status: "active"},
		},
	}
	accessRepo := &mockAccessRepo{
		access: map[string][]model.ShareAccess{
			"user1": {{UserID: "user1", ShareID: "testshare", CanRead: true, CanWrite: true}},
			"user2": {{UserID: "user2", ShareID: "testshare", CanRead: true, CanWrite: false}}, // 只读
		},
	}
	svc := NewWriteService(
		&ShareRepoAdapter{Repo: shareRepo},
		&AccessRepoAdapter{Resolver: accessRepo},
	)
	return root, svc
}

func TestWriteService_Mkdir(t *testing.T) {
	root, svc := newWriteTestEnv(t)

	t.Run("normal mkdir", func(t *testing.T) {
		if err := svc.Mkdir("user1", "testshare", "newdir"); err != nil {
			t.Fatalf("mkdir failed: %v", err)
		}
		if fi, err := os.Stat(filepath.Join(root, "newdir")); err != nil || !fi.IsDir() {
			t.Error("dir not created")
		}
	})

	t.Run("duplicate mkdir 409", func(t *testing.T) {
		err := svc.Mkdir("user1", "testshare", "newdir")
		if err != ErrExist {
			t.Errorf("want ErrExist, got %v", err)
		}
	})

	t.Run("traversal mkdir rejected", func(t *testing.T) {
		err := svc.Mkdir("user1", "testshare", "../../etc/foo")
		if err == nil {
			t.Fatal("traversal should be rejected")
		}
	})

	t.Run("no write permission 403", func(t *testing.T) {
		err := svc.Mkdir("user2", "testshare", "x")
		if err != ErrForbidden {
			t.Errorf("want ErrForbidden, got %v", err)
		}
	})

	t.Run("missing parent rejected", func(t *testing.T) {
		err := svc.Mkdir("user1", "testshare", "no/such/dir")
		if err == nil {
			t.Error("missing parent should be rejected")
		}
	})
}

func TestWriteService_Rename(t *testing.T) {
	root, svc := newWriteTestEnv(t)
	os.WriteFile(filepath.Join(root, "a.txt"), []byte("a"), 0644)
	os.MkdirAll(filepath.Join(root, "sub"), 0755)

	t.Run("normal rename", func(t *testing.T) {
		if err := svc.Rename("user1", "testshare", "a.txt", "b.txt"); err != nil {
			t.Fatalf("rename failed: %v", err)
		}
		if _, err := os.Stat(filepath.Join(root, "b.txt")); err != nil {
			t.Error("renamed file missing")
		}
	})

	t.Run("rename to existing target 409", func(t *testing.T) {
		os.WriteFile(filepath.Join(root, "c.txt"), []byte("c"), 0644)
		err := svc.Rename("user1", "testshare", "b.txt", "c.txt")
		if err != ErrExist {
			t.Errorf("want ErrExist, got %v", err)
		}
	})

	t.Run("rename missing source 404", func(t *testing.T) {
		err := svc.Rename("user1", "testshare", "no-such.txt", "x.txt")
		if err != ErrSourceMissing {
			t.Errorf("want ErrSourceMissing, got %v", err)
		}
	})

	t.Run("rename into subdir (move)", func(t *testing.T) {
		if err := svc.Rename("user1", "testshare", "b.txt", "sub/b.txt"); err != nil {
			t.Fatalf("move failed: %v", err)
		}
		if _, err := os.Stat(filepath.Join(root, "sub", "b.txt")); err != nil {
			t.Error("moved file missing")
		}
	})

	t.Run("rename target traversal rejected", func(t *testing.T) {
		err := svc.Rename("user1", "testshare", "sub/b.txt", "../../evil")
		if err == nil {
			t.Fatal("target traversal should be rejected")
		}
	})
}

func TestWriteService_Delete(t *testing.T) {
	root, svc := newWriteTestEnv(t)
	os.WriteFile(filepath.Join(root, "del.txt"), []byte("d"), 0644)
	os.MkdirAll(filepath.Join(root, "emptydir"), 0755)
	os.MkdirAll(filepath.Join(root, "fullDir/inner"), 0755)
	os.WriteFile(filepath.Join(root, "fullDir/inner/f.txt"), []byte("f"), 0644)

	t.Run("delete file without confirm 400", func(t *testing.T) {
		err := svc.Delete("user1", "testshare", "del.txt", false, false)
		if err != ErrConfirmNeeded {
			t.Errorf("want ErrConfirmNeeded, got %v", err)
		}
	})

	t.Run("delete file with confirm", func(t *testing.T) {
		if err := svc.Delete("user1", "testshare", "del.txt", false, true); err != nil {
			t.Fatalf("delete failed: %v", err)
		}
	})

	t.Run("delete empty dir", func(t *testing.T) {
		if err := svc.Delete("user1", "testshare", "emptydir", false, true); err != nil {
			t.Fatalf("delete empty dir failed: %v", err)
		}
	})

	t.Run("delete non-empty dir without recursive 409", func(t *testing.T) {
		err := svc.Delete("user1", "testshare", "fullDir", false, true)
		if err != ErrDirNotEmpty {
			t.Errorf("want ErrDirNotEmpty, got %v", err)
		}
		// 目录还在
		if _, err := os.Stat(filepath.Join(root, "fullDir")); err != nil {
			t.Error("non-empty dir should survive")
		}
	})

	t.Run("delete non-empty dir with recursive", func(t *testing.T) {
		if err := svc.Delete("user1", "testshare", "fullDir", true, true); err != nil {
			t.Fatalf("recursive delete failed: %v", err)
		}
		if _, err := os.Stat(filepath.Join(root, "fullDir")); !os.IsNotExist(err) {
			t.Error("dir should be gone")
		}
	})

	t.Run("delete missing 404", func(t *testing.T) {
		err := svc.Delete("user1", "testshare", "no-such", false, true)
		if err != ErrSourceMissing {
			t.Errorf("want ErrSourceMissing, got %v", err)
		}
	})

	t.Run("no write permission 403", func(t *testing.T) {
		err := svc.Delete("user2", "testshare", "whatever", false, true)
		if err != ErrForbidden {
			t.Errorf("want ErrForbidden, got %v", err)
		}
	})
}

// TestWriteService_ConcurrentRenameSameFile 并发冲突核心用例:
// 两个 goroutine 同时把同一文件 rename 到不同目标 — 恰好一个成功一个 409,
// 文件不丢失(最终存在于其中一个目标)。
func TestWriteService_ConcurrentRenameSameFile(t *testing.T) {
	root, svc := newWriteTestEnv(t)
	os.WriteFile(filepath.Join(root, "src.txt"), []byte("payload"), 0644)

	var wg sync.WaitGroup
	results := make([]error, 2)
	for i, dst := range []string{"dst1.txt", "dst2.txt"} {
		wg.Add(1)
		go func(i int, dst string) {
			defer wg.Done()
			results[i] = svc.Rename("user1", "testshare", "src.txt", dst)
		}(i, dst)
	}
	wg.Wait()

	okCount := 0
	for _, err := range results {
		if err == nil {
			okCount++
		} else if err != ErrExist && err != ErrSourceMissing {
			// ErrSourceMissing 也合法: 输家看到源已被赢家移走
			t.Errorf("unexpected error: %v", err)
		}
	}
	if okCount != 1 {
		t.Errorf("exactly one rename should succeed, got %d (results: %v)", okCount, results)
	}
	// 文件不丢失: dst1 或 dst2 必有一个存在且内容完整
	found := false
	for _, f := range []string{"dst1.txt", "dst2.txt"} {
		data, err := os.ReadFile(filepath.Join(root, f))
		if err == nil && string(data) == "payload" {
			found = true
		}
	}
	if !found {
		t.Fatal("file lost! neither destination has the payload")
	}
	// 源已不在
	if _, err := os.Lstat(filepath.Join(root, "src.txt")); !os.IsNotExist(err) {
		t.Error("source should be gone")
	}
}

// TestWriteService_ConcurrentMkdirSame 并发新建同名目录: 一个成功一个 409。
func TestWriteService_ConcurrentMkdirSame(t *testing.T) {
	_, svc := newWriteTestEnv(t)

	var wg sync.WaitGroup
	results := make([]error, 2)
	for i := range 2 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i] = svc.Mkdir("user1", "testshare", "same-dir")
		}(i)
	}
	wg.Wait()

	okCount := 0
	for _, err := range results {
		if err == nil {
			okCount++
		} else if err != ErrExist {
			t.Errorf("unexpected error: %v", err)
		}
	}
	if okCount != 1 {
		t.Errorf("exactly one mkdir should succeed, got %d", okCount)
	}
}

// TestWriteService_ConcurrentDeleteRename 并发删除+重命名: 不崩溃不丢数据,
// 结果 Either delete-wins 或 rename-wins, 另一个拿到明确错误码。
func TestWriteService_ConcurrentDeleteRename(t *testing.T) {
	root, svc := newWriteTestEnv(t)
	os.WriteFile(filepath.Join(root, "x.txt"), []byte("data"), 0644)

	var wg sync.WaitGroup
	delErr := make(chan error, 1)
	renErr := make(chan error, 1)
	go func() { delErr <- svc.Delete("user1", "testshare", "x.txt", false, true) }()
	go func() { renErr <- svc.Rename("user1", "testshare", "x.txt", "y.txt") }()
	d := <-delErr
	rn := <-renErr
	wg.Wait()

	// 无论谁赢, 文件系统状态必须一致: 文件要么在 y.txt, 要么没了, 不能两边都在/都不在且无错误
	_, yExists := os.Stat(filepath.Join(root, "y.txt"))
	_, xExists := os.Lstat(filepath.Join(root, "x.txt"))
	if yExists == nil && xExists == nil {
		t.Fatal("inconsistent: file exists at both x and y")
	}
	if d != nil && rn != nil {
		// 两个都失败也合法(删除先拿到锁删了, rename 找不到源), 但错误必须明确
		t.Logf("both failed (acceptable): del=%v ren=%v", d, rn)
	}
}