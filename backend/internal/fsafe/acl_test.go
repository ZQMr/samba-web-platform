// acl_test.go — 目录级路径 ACL 纯逻辑单测(2026-12-11)。
// 覆盖安全红线: 同名前缀防穿越(/MUSICS 不得匹配 /MUSIC)、".." 拒绝、
// 绝对路径拒绝、空字节拒绝、归一化、fail-closed。
package fsafe

import "testing"

func TestNormalizeACLPath(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", "/"},
		{".", "/"},
		{"/", "/"},
		{"MUSIC", "/MUSIC"},
		{"/MUSIC", "/MUSIC"},
		{"/MUSIC/", "/MUSIC"},
		{"//MUSIC//", "/MUSIC"},
		{"/a/b/c", "/a/b/c"},
		{"  /DJI-Action4  ", "/DJI-Action4"},
	}
	for _, c := range cases {
		got, err := NormalizeACLPath(c.in)
		if err != nil || got != c.want {
			t.Errorf("NormalizeACLPath(%q) = %q, %v; want %q, nil", c.in, got, err, c.want)
		}
	}
	bad := []string{"../etc", "/a/../b", "/..", "\x00abc", `C:\evil`, "/a\\b"}
	for _, in := range bad {
		if _, err := NormalizeACLPath(in); err == nil {
			t.Errorf("NormalizeACLPath(%q) should fail", in)
		}
	}
}

func TestWithinACL(t *testing.T) {
	cases := []struct {
		acl, userPath string
		want          bool
	}{
		// 整盘授权
		{"/", "", true},
		{"/", "anything/deep/file.txt", true},
		// 精确子树
		{"/MUSIC", "MUSIC", true},
		{"/MUSIC", "MUSIC/", true},
		{"/MUSIC", "MUSIC/song.mp3", true},
		{"/MUSIC", "MUSIC/a/b/c.flac", true},
		// 同名前缀防穿越(核心红线): /MUSICS 不是 /MUSIC 的子树
		{"/MUSIC", "MUSICS", false},
		{"/MUSIC", "MUSICS/song.mp3", false},
		{"/MUSIC", "MUSICX/y", false},
		{"/MUSIC", "MUsic/song.mp3", false}, // 大小写敏感(Linux 语义)
		// 兄弟目录/父级/根下其他文件
		{"/MUSIC", "Wechat-Backup", false},
		{"/MUSIC", "Wechat-Backup/2024", false},
		{"/MUSIC", "", false},
		{"/MUSIC", "other/file.txt", false},
		// 深层 ACL 前缀同样防同名
		{"/data/backups", "data/backups2/x", false},
		{"/data/backups", "data/backups/x", true},
		// ".." 穿越(fail-closed, 即使 fsafe.ResolvePath 之前拦过)
		{"/MUSIC", "../etc/passwd", false},
		{"/MUSIC", "MUSIC/../../etc", false},
		{"/", "../etc/passwd", false},
		// 绝对路径拒绝
		{"/MUSIC", "/MUSIC/song.mp3", false},
		// 非法 ACL 本身 → fail-closed 全拒
		{"../evil", "anything", false},
		{"", "", true}, // "" 归一化为 "/" = 整盘
	}
	for _, c := range cases {
		if got := WithinACL(c.acl, c.userPath); got != c.want {
			t.Errorf("WithinACL(%q, %q) = %v; want %v", c.acl, c.userPath, got, c.want)
		}
	}
}

func TestCheckACLError(t *testing.T) {
	if err := CheckACL("/MUSIC", "MUSIC/x.mp3"); err != nil {
		t.Errorf("valid path should pass: %v", err)
	}
	if err := CheckACL("/MUSIC", "Wechat-Backup/x"); err == nil {
		t.Error("outside path should fail")
	}
}

func TestACLRoots(t *testing.T) {
	got := ACLRoots([]string{"/MUSIC", "MUSIC/", "/", "/DJI", "../evil", ""})
	// 期望: /MUSIC 与 /DJI(去重后), "/" 与非法值剔除
	if len(got) != 2 {
		t.Fatalf("ACLRoots = %v; want [/MUSIC /DJI] (2 entries)", got)
	}
	seen := map[string]bool{}
	for _, g := range got {
		if seen[g] {
			t.Errorf("duplicate root %q", g)
		}
		seen[g] = true
	}
	if !seen["/MUSIC"] || !seen["/DJI"] {
		t.Errorf("ACLRoots = %v; want contains /MUSIC and /DJI", got)
	}
}