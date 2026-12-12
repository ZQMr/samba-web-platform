package fsafe

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveWritePath(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()

	// 正常结构: root/sub/ 存在
	os.MkdirAll(filepath.Join(root, "sub"), 0755)
	os.WriteFile(filepath.Join(root, "existing.txt"), []byte("x"), 0644)

	t.Run("mkdir traversal rejected", func(t *testing.T) {
		// mkdir ../../etc/foo — '..' 组件直接拒
		_, _, err := ResolveWritePath(root, "../../etc/foo")
		if err == nil {
			t.Fatal("expected rejection")
		}
		if !errors_Is(err, ErrPathEscape) {
			t.Errorf("want ErrPathEscape, got %v", err)
		}
	})

	t.Run("mkdir through symlinked parent dir rejected", func(t *testing.T) {
		// 共享内放一个指向根外的符号链接目录, 在其下新建必须拒绝
		os.Symlink(outside, filepath.Join(root, "evil-dir"))
		_, _, err := ResolveWritePath(root, "evil-dir/newfile.txt")
		if err == nil {
			t.Fatal("symlinked parent escape should be rejected")
		}
		if !strings.Contains(err.Error(), "escapes root") {
			t.Errorf("want escape error, got %v", err)
		}
	})

	t.Run("mkdir through symlinked grandparent rejected", func(t *testing.T) {
		// 多级: root/a/link(->outside)/newfile
		os.MkdirAll(filepath.Join(root, "a"), 0755)
		os.Symlink(outside, filepath.Join(root, "a", "link"))
		_, _, err := ResolveWritePath(root, "a/link/newfile.txt")
		if err == nil {
			t.Fatal("symlinked grandparent escape should be rejected")
		}
	})

	t.Run("normal mkdir in existing subdir passes", func(t *testing.T) {
		parent, name, err := ResolveWritePath(root, "sub/newdir")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if parent != filepath.Join(root, "sub") {
			t.Errorf("parent = %q", parent)
		}
		if name != "newdir" {
			t.Errorf("name = %q", name)
		}
	})

	t.Run("mkdir in root passes", func(t *testing.T) {
		parent, name, err := ResolveWritePath(root, "topdir")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if parent != root || name != "topdir" {
			t.Errorf("got (%q, %q)", parent, name)
		}
	})

	t.Run("missing parent rejected", func(t *testing.T) {
		_, _, err := ResolveWritePath(root, "no-such-dir/newfile.txt")
		if err == nil {
			t.Fatal("missing parent should be rejected (no implicit mkdir -p)")
		}
		if !errors_Is(err, ErrParentMissing) {
			t.Errorf("want ErrParentMissing, got %v", err)
		}
	})

	t.Run("target is escaping symlink rejected", func(t *testing.T) {
		// delete/rename 一个指向根外的符号链接目标(目标文件必须存在才是真逃逸)
		os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), 0644)
		os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(root, "evil-file"))
		_, _, err := ResolveWritePath(root, "evil-file")
		if err == nil {
			t.Fatal("escaping symlink target should be rejected")
		}
		if !strings.Contains(err.Error(), "escapes root") {
			t.Errorf("want escape error, got %v", err)
		}
	})

	t.Run("dangling symlink target allowed (op acts on link)", func(t *testing.T) {
		os.Symlink(filepath.Join(outside, "gone.txt"), filepath.Join(root, "dangling"))
		os.Remove(filepath.Join(outside, "gone.txt"))
		_, name, err := ResolveWritePath(root, "dangling")
		if err != nil {
			t.Fatalf("dangling symlink should pass (delete acts on link itself): %v", err)
		}
		if name != "dangling" {
			t.Errorf("name = %q", name)
		}
	})

	t.Run("empty path rejected", func(t *testing.T) {
		_, _, err := ResolveWritePath(root, "")
		if !errors_Is(err, ErrEmptyPath) {
			t.Errorf("want ErrEmptyPath, got %v", err)
		}
	})

	t.Run("absolute path rejected", func(t *testing.T) {
		_, _, err := ResolveWritePath(root, "/etc/foo")
		if !errors_Is(err, ErrPathEscape) {
			t.Errorf("want ErrPathEscape, got %v", err)
		}
	})

	t.Run("null byte rejected", func(t *testing.T) {
		_, _, err := ResolveWritePath(root, "sub\x00evil")
		if !errors_Is(err, ErrPathEscape) {
			t.Errorf("want ErrPathEscape, got %v", err)
		}
	})

	t.Run("ancestor is file not dir rejected", func(t *testing.T) {
		_, _, err := ResolveWritePath(root, "existing.txt/child")
		if err == nil {
			t.Fatal("file as ancestor should be rejected")
		}
		if !strings.Contains(err.Error(), "not a directory") {
			t.Errorf("want not-a-dir error, got %v", err)
		}
	})

	t.Run("symlink to inside dir as parent allowed", func(t *testing.T) {
		// 共享内自链接: root/link -> root/sub, 在 link/ 下新建合法
		os.Symlink(filepath.Join(root, "sub"), filepath.Join(root, "link"))
		parent, name, err := ResolveWritePath(root, "link/inside-ok")
		if err != nil {
			t.Fatalf("in-root symlink parent should pass: %v", err)
		}
		if name != "inside-ok" {
			t.Errorf("name = %q", name)
		}
		if !withinRoot(root, parent) {
			t.Errorf("parent %q escaped root", parent)
		}
	})
}

// errors_Is 包装 errors.Is(避免测试文件顶部重复 import)
func errors_Is(err, target error) bool {
	return err != nil && (err == target || strings.Contains(err.Error(), target.Error()))
}

var _ = os.TempDir