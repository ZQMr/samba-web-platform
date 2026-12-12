// acl.go — 目录级路径 ACL 的纯逻辑(2026-12-11 新增)。
//
// 语义: 角色授权 role_share_access.allowed_path 限定用户在该共享内
// 可触达的子树。"/" = 整盘; "/DJI-Action4" = 仅限该目录及其全部子代。
//
// 安全红线(防穿越铁律):
//   - 一切比对基于 Clean 后的相对路径 + "/" 分隔符边界,
//     绝不裸用 strings.HasPrefix("/data", "/database") 式的字符串前缀
//     (同名前缀目录 /data-evil 不得匹配 /data);
//   - 含 ".." 组件、绝对路径、空字节的输入一律拒绝(fail-closed);
//   - 本文件只做纯字符串/路径运算, 不碰文件系统 — 符号链接逃逸由
//     fsafe.ResolvePath/ResolveWritePath 在解析绝对路径时另行拦截,
//     两层防线叠加(先 ACL 后 fsafe, 顺序见 service 层)。
package fsafe

import (
	"errors"
	"fmt"
	"path"
	"strings"
)

var (
	// ErrACLInvalid allowed_path 或 userPath 非法(空字节/绝对路径/".." 组件)。
	ErrACLInvalid = errors.New("invalid acl path")
	// ErrOutsideACL 目标路径落在授权子树之外(越权访问, handler 映射 403)。
	ErrOutsideACL = errors.New("path outside allowed directory")
)

// NormalizeACLPath 归一化管理员录入的 allowed_path:
// ""/"." → "/"; "DJI-Action4" → "/DJI-Action4"; "/a/b/" → "/a/b"。
// 拒绝: 空字节、".." 组件、Windows 盘符风格反斜杠不做特殊处理(按普通字符,
// Linux 挂载点上反斜杠是合法文件名字符, 但作为 ACL 前缀会产生歧义 — 直接拒)。
func NormalizeACLPath(p string) (string, error) {
	if strings.ContainsRune(p, 0) {
		return "", fmt.Errorf("%w: null byte", ErrACLInvalid)
	}
	if strings.ContainsRune(p, '\\') {
		return "", fmt.Errorf("%w: backslash not allowed", ErrACLInvalid)
	}
	t := strings.TrimSpace(p)
	if t == "" || t == "." {
		return "/", nil
	}
	// 逐组件校验: 拒绝 ".."(防管理员自己存进一个逃逸前缀)
	for _, comp := range strings.Split(t, "/") {
		if comp == ".." {
			return "", fmt.Errorf("%w: '..' component not allowed in acl path: %q", ErrACLInvalid, p)
		}
	}
	clean := path.Clean("/" + strings.TrimPrefix(t, "/"))
	if clean == "//" || clean == "." {
		return "/", nil
	}
	return clean, nil
}

// WithinACL 判断 share 内相对路径 userPath 是否落在授权前缀 aclPath 子树内。
// 规则(严格目录边界, 防同名前缀):
//   - aclPath == "/" → 任何合法相对路径都在盘内;
//   - 否则 rel == acl(去首斜杠) 或 rel 以 acl+"/" 开头才放行 —
//     "/MUSIC" 匹配 "/MUSIC/x.mp3", 但绝不匹配 "/MUSICS/x.mp3";
//   - userPath 含 ".." 组件/空字节 → 拒绝(fail-closed, 即使 fsafe 已拦过一道,
//     ACL 层独立再拦一次, 纵深防御);
//   - 解析失败一律 false(默认拒绝)。
func WithinACL(aclPath, userPath string) bool {
	acl, err := NormalizeACLPath(aclPath)
	if err != nil {
		return false // 库里存了非法 ACL → fail-closed
	}
	rel, err := normalizeUserRel(userPath)
	if err != nil {
		return false
	}
	if acl == "/" {
		return true
	}
	prefix := strings.TrimPrefix(acl, "/") // "MUSIC"
	if rel == prefix {
		return true
	}
	return strings.HasPrefix(rel, prefix+"/")
}

// CheckACL 带错误返回的 WithinACL(越权时返回 ErrOutsideACL 包装, 便于审计日志)。
func CheckACL(aclPath, userPath string) error {
	if WithinACL(aclPath, userPath) {
		return nil
	}
	return fmt.Errorf("%w: acl=%q path=%q", ErrOutsideACL, aclPath, userPath)
}

// normalizeUserRel 把用户相对路径规范化为无首斜杠、Clean 过的形式。
// 拒绝空字节/绝对路径/".." 组件; ""与"/"是合法的根引用(返回 ".")。
func normalizeUserRel(userPath string) (string, error) {
	if strings.ContainsRune(userPath, 0) {
		return "", fmt.Errorf("%w: null byte", ErrACLInvalid)
	}
	t := strings.TrimSpace(userPath)
	if t == "" || t == "/" || t == "." {
		return ".", nil
	}
	if strings.HasPrefix(t, "/") {
		return "", fmt.Errorf("%w: absolute path not allowed: %q", ErrACLInvalid, userPath)
	}
	comps := make([]string, 0, 4)
	for _, c := range strings.Split(t, "/") {
		switch c {
		case "", ".":
			continue
		case "..":
			return "", fmt.Errorf("%w: '..' component not allowed: %q", ErrACLInvalid, userPath)
		default:
			comps = append(comps, c)
		}
	}
	if len(comps) == 0 {
		return ".", nil
	}
	return path.Join(comps...), nil
}

// ACLRoots 从授权列表提取某共享的全部 allowed_path(去重, 归一化后)。
// 供 ListDir 根目录过滤兄弟条目用: 用户只应看到这些子树(及通往它们的祖先链)。
func ACLRoots(acls []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(acls))
	for _, a := range acls {
		n, err := NormalizeACLPath(a)
		if err != nil || n == "/" || seen[n] {
			continue // 非法 ACL 跳过(fail-closed: 它本来也不会放行任何路径)
		}
		seen[n] = true
		out = append(out, n)
	}
	return out
}