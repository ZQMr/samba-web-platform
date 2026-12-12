package fsafe

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolvePath(t *testing.T) {
	// 建临时目录模拟共享根
	root := t.TempDir()
	// 在根内建一个正常文件和一个子目录
	os.WriteFile(filepath.Join(root, "normal.txt"), []byte("hello"), 0644)
	os.MkdirAll(filepath.Join(root, "subdir"), 0755)
	os.WriteFile(filepath.Join(root, "subdir", "inner.txt"), []byte("inner"), 0644)

	tests := []struct {
		name    string
		userPath string
		wantErr  bool
		wantRel  string // 期望的相对路径(空=只检查不报错)
	}{
		// 正常路径
		{"normal file", "normal.txt", false, "normal.txt"},
		{"subdir file", "subdir/inner.txt", false, filepath.Join("subdir", "inner.txt")},
		{"empty path = root", "", false, ""},
		{"slash path = root", "/", false, ""},
		{"dot path = root", ".", false, ""},
		{"trailing slash", "subdir/", false, "subdir"},
		{"double slash", "subdir//inner.txt", false, filepath.Join("subdir", "inner.txt")},

		// 穿越攻击 — 全部必须拒绝
		{"dotdot traversal", "../../etc/passwd", true, ""},
		{"dotdot single", "../etc/passwd", true, ""},
		{"dotdot middle", "subdir/../../etc/passwd", true, ""},
		{"encoded dotdot (already decoded)", "%2e%2e%2fetc%2fpasswd", false, "%2e%2e%2fetc%2fpasswd"}, // URL 编码变体在 HTTP 层已解码, 到 fsafe 时已是普通文件名
		{"absolute path", "/etc/passwd", true, ""},
		{"absolute path with root prefix", root + "/etc/passwd", true, ""},
		{"null byte", "normal.txt\x00.jpg", true, ""},
		{"dotdot in middle of name", "a..b", false, "a..b"}, // 合法文件名, 不是组件
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ResolvePath(root, tt.userPath)
			if tt.wantErr {
				if err == nil {
					t.Errorf("ResolvePath(%q) = %q, want error", tt.userPath, got)
				}
				return
			}
			if err != nil {
				t.Errorf("ResolvePath(%q) unexpected error: %v", tt.userPath, err)
				return
			}
			// 验证结果在 root 内
			rel, _ := filepath.Rel(root, got)
			if tt.wantRel != "" && rel != tt.wantRel {
				t.Errorf("ResolvePath(%q) = %q (rel=%q), want rel=%q", tt.userPath, got, rel, tt.wantRel)
			}
			if !strings.HasPrefix(rel, "..") && rel != ".." {
				// ok
			} else {
				t.Errorf("ResolvePath(%q) escaped root: %q", tt.userPath, got)
			}
		})
	}
}

func TestResolvePathSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()

	// 在共享根内建一个指向根外的符号链接
	escapeLink := filepath.Join(root, "escape.link")
	os.Symlink(filepath.Join(outside, "secret.txt"), escapeLink)
	os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), 0644)

	// 在共享根内建一个指向根内的合法符号链接
	innerDir := filepath.Join(root, "real")
	os.MkdirAll(innerDir, 0755)
	os.WriteFile(filepath.Join(innerDir, "target.txt"), []byte("target"), 0644)
	goodLink := filepath.Join(root, "good.link")
	os.Symlink(filepath.Join(innerDir, "target.txt"), goodLink)

	t.Run("symlink escape rejected", func(t *testing.T) {
		_, err := ResolvePath(root, "escape.link")
		if err == nil {
			t.Error("symlink escape should be rejected")
		}
		if !strings.Contains(err.Error(), "escapes") {
			t.Errorf("expected escape error, got: %v", err)
		}
	})

	t.Run("symlink to inside allowed", func(t *testing.T) {
		got, err := ResolvePath(root, "good.link")
		if err != nil {
			t.Errorf("good symlink should be allowed: %v", err)
			return
		}
		// 解析后应指向 real/target.txt
		rel, _ := filepath.Rel(root, got)
		if rel != filepath.Join("real", "target.txt") {
			t.Errorf("resolved to %q, want real/target.txt", rel)
		}
	})

	t.Run("nonexistent path passes through", func(t *testing.T) {
		_, err := ResolvePath(root, "no-such-file.txt")
		// 不存在不是逃逸, 应放行让上层报 404
		if err != nil {
			t.Errorf("nonexistent should pass through, got: %v", err)
		}
	})
}

func TestWithinRoot(t *testing.T) {
	tests := []struct {
		root, path string
		want       bool
	}{
		{"/mnt/shares/testpub", "/mnt/shares/testpub", true},
		{"/mnt/shares/testpub", "/mnt/shares/testpub/file.txt", true},
		{"/mnt/shares/testpub", "/mnt/shares/testpub/sub/file.txt", true},
		{"/mnt/shares/testpub", "/mnt/shares/testpubx", false},       // 前缀相似但不是子目录
		{"/mnt/shares/testpub", "/mnt/shares/other", false},
		{"/mnt/shares/testpub", "/etc/passwd", false},
		{"/mnt/shares/testpub", "/", false},
	}
	for _, tt := range tests {
		t.Run(tt.root+" vs "+tt.path, func(t *testing.T) {
			got := withinRoot(tt.root, tt.path)
			if got != tt.want {
				t.Errorf("withinRoot(%q, %q) = %v, want %v", tt.root, tt.path, got, tt.want)
			}
		})
	}
}