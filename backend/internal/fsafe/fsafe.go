// Package fsafe 路径安全: 把用户提供的相对路径安全地解析到共享根目录内。
//
// 威胁模型(阶段 2a 只读场景):
//   - 路径穿越: ../../etc/passwd、编码变体 %2e%2e%2f(由 HTTP 层解码后到达这里)、
//     绝对路径 /etc/passwd、空字节注入;
//   - 符号链接逃逸: 共享内 ln -s /etc/passwd evil.link, 若直接跟随会读到根外文件。
//
// 策略(默认不跟随逃逸出根的链接):
//  1. 拒绝绝对路径、空字节、"."/".." 组件(在拼接前就拦掉, 不依赖 Clean);
//  2. filepath.Clean 规范化后做 shareRoot 前缀校验(防 Clean 后仍逃逸的边角);
//  3. EvalSymlinks 解析真实路径后**重新**做前缀校验 — 链接目标逃出根即拒绝;
//     链接指向根内其他位置则放行(合法场景: 共享内自链接)。
package fsafe

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

var (
	// ErrPathEscape 用户路径越出共享根(穿越或符号链接逃逸)。
	ErrPathEscape = errors.New("path escapes share root")
	// ErrEmptyPath 空路径。
	ErrEmptyPath = errors.New("empty path")
)

// notDirError 写路径父链上的组件已存在但不是目录(符号链接解析后仍非目录)。
// 匹配语义(2026-12-16, 两个哨兵都要命中):
//   - errors.Is(err, ErrNotDir)     → true  (handler 细分映射 400)
//   - errors.Is(err, ErrPathEscape) → true  (旧调用方一律 403 的语义不变, fail-closed)
// 实现: Is 方法匹配 ErrNotDir; Unwrap 返回 ErrPathEscape 供 errors.Is 继续下钻。
type notDirError struct{ msg string }

func (e *notDirError) Error() string  { return e.msg }
func (e *notDirError) Is(t error) bool { return t == ErrNotDir }
func (e *notDirError) Unwrap() error  { return ErrPathEscape }

// ErrNotDir 包级哨兵: 父链组件不是目录。
var ErrNotDir = errors.New("ancestor is not a directory")

// NewNotDir 构造 "ancestor %q is not a directory" 错误。
func NewNotDir(ancestor string) error {
	return &notDirError{msg: "path escapes share root: ancestor " + strconv.Quote(ancestor) + " is not a directory"}
}

// ResolvePath 把用户相对路径 userPath 解析为 shareRoot 内的绝对路径。
// shareRoot 必须是已 Clean 的绝对路径(调用方保证, 来自 DB mount_point)。
// userPath 允许为空(表示根目录本身)或 "/"。
// 返回解析后的绝对路径; 任何越权/非法输入返回 ErrPathEscape/ErrEmptyPath 包装错误。
func ResolvePath(shareRoot, userPath string) (string, error) {
	// 1. shareRoot 自身必须是绝对路径且已规范化
	if !filepath.IsAbs(shareRoot) {
		return "", fmt.Errorf("share root must be absolute: %q", shareRoot)
	}
	shareRoot = filepath.Clean(shareRoot)

	// 2. 空字节注入直接拒(内核层面也是非法的, 但提前拦防绕过)
	if strings.ContainsRune(userPath, 0) {
		return "", fmt.Errorf("%w: null byte in path", ErrPathEscape)
	}

	// 3. 空路径 = 根目录
	trimmed := strings.TrimSpace(userPath)
	if trimmed == "" || trimmed == "/" || trimmed == "." {
		return shareRoot, nil
	}

	// 4. 绝对路径拒绝(用户路径必须是相对的)
	if filepath.IsAbs(trimmed) || strings.HasPrefix(trimmed, "/") {
		return "", fmt.Errorf("%w: absolute path not allowed: %q", ErrPathEscape, userPath)
	}

	// 5. 逐组件检查: 拒绝 ".." 组件(在 Clean 之前拦, 语义最清晰)
	//    同时拒绝 "." 组件(无意义但无害, 统一清掉)
	parts := strings.Split(trimmed, "/")
	cleaned := make([]string, 0, len(parts))
	for _, p := range parts {
		switch p {
		case "":
			// 连续斜杠, 跳过
			continue
		case ".":
			continue
		case "..":
			return "", fmt.Errorf("%w: '..' component not allowed: %q", ErrPathEscape, userPath)
		default:
			cleaned = append(cleaned, p)
		}
	}
	if len(cleaned) == 0 {
		return shareRoot, nil
	}
	rel := filepath.Join(cleaned...)

	// 6. 拼接后 Clean + 前缀校验(防 Join 后仍逃逸的边角, 如符号链接组件)
	joined := filepath.Join(shareRoot, rel)
	joined = filepath.Clean(joined)
	if !withinRoot(shareRoot, joined) {
		return "", fmt.Errorf("%w: %q resolves outside root", ErrPathEscape, userPath)
	}

	// 7. 符号链接解析 + 二次前缀校验(EvalSymlinks 跟随所有链接,
	//    若最终目标逃出根则拒绝; 链接不存在时 EvalSymlinks 报错, 放行让
	//    上层 os.Stat/Open 报"不存在" — 不存在的链接不构成逃逸)
	resolved, err := filepath.EvalSymlinks(joined)
	if err != nil {
		// 路径不存在(ENOENT)或其他错误: 不是逃逸, 放行给上层处理
		if errors.Is(err, os.ErrNotExist) {
			return joined, nil
		}
		// 其他错误(如 ELOOP 循环链接): 拒绝
		return "", fmt.Errorf("%w: symlink resolution failed: %v", ErrPathEscape, err)
	}
	resolved = filepath.Clean(resolved)
	if !withinRoot(shareRoot, resolved) {
		return "", fmt.Errorf("%w: symlink target escapes root: %q -> %q", ErrPathEscape, userPath, resolved)
	}

	return resolved, nil
}

// withinRoot 检查 path 是否在 root 内(root 自身也算)。
// 用 filepath.Rel 而非字符串前缀, 防 /mnt/shares/testpub 匹配 /mnt/shares/testpub evil。
func withinRoot(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return rel == "." || (!strings.HasPrefix(rel, "..") && rel != ".." && !strings.Contains(rel, "/../"))
}