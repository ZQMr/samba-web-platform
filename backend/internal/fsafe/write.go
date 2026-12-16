package fsafe

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ResolveWritePath 解析写操作(mkdir/rename/delete)的目标路径。
//
// 与 ResolvePath 的关键区别:
//   - 写操作的目标经常不存在, ResolvePath 对不存在路径是 pass-through,
//     无法保证父目录链安全(攻击者可在共享内放一个指向外部的符号链接目录,
//     再在其下 mkdir — 父目录链校验必须逐级做);
//   - 本函数逐级 Walk: 从 shareRoot 开始, 每一级已存在的祖先组件都
//     EvalSymlinks 后重新做前缀校验, 任何一级逃出根即拒绝;
//   - 父目录必须存在(不创建中间目录, MVP 语义), 不存在返回 ErrParentMissing;
//   - 目标已存在且是符号链接时, 同样解析后校验(防 delete/rename 经链接打到根外)。
//
// 返回 (parentDir, targetName, error):
//
//	parentDir  已验证安全的父目录绝对路径(EvalSymlinks 后)
//	targetName 目标文件名(最后一级组件)
func ResolveWritePath(shareRoot, userPath string) (string, string, error) {
	if !filepath.IsAbs(shareRoot) {
		return "", "", fmt.Errorf("share root must be absolute: %q", shareRoot)
	}
	shareRoot = filepath.Clean(shareRoot)

	if strings.ContainsRune(userPath, 0) {
		return "", "", fmt.Errorf("%w: null byte in path", ErrPathEscape)
	}

	trimmed := strings.TrimSpace(userPath)
	if trimmed == "" || trimmed == "/" || trimmed == "." {
		return "", "", ErrEmptyPath // 写操作不允许以根为目标(mkdir 根/rename 根无意义)
	}
	if filepath.IsAbs(trimmed) || strings.HasPrefix(trimmed, "/") {
		return "", "", fmt.Errorf("%w: absolute path not allowed: %q", ErrPathEscape, userPath)
	}

	parts := strings.Split(trimmed, "/")
	cleaned := make([]string, 0, len(parts))
	for _, p := range parts {
		switch p {
		case "", ".":
			continue
		case "..":
			return "", "", fmt.Errorf("%w: '..' component not allowed: %q", ErrPathEscape, userPath)
		default:
			cleaned = append(cleaned, p)
		}
	}
	if len(cleaned) == 0 {
		return "", "", ErrEmptyPath
	}

	targetName := cleaned[len(cleaned)-1]
	ancestors := cleaned[:len(cleaned)-1]

	// 逐级走父目录链: 每级必须已存在、必须是目录、EvalSymlinks 后必须在根内
	cur := shareRoot
	for i, comp := range ancestors {
		cur = filepath.Join(cur, comp)
		fi, err := os.Lstat(cur)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return "", "", fmt.Errorf("%w: %q (missing at level %d: %q)", ErrParentMissing, userPath, i+1, comp)
			}
			// CIFS 等文件系统对 root 属主的符号链接可能拒绝普通进程 lstat(EACCES):
			// 无法检查就当逃逸拒掉(写操作宁可误拒不可放过)
			return "", "", fmt.Errorf("%w: ancestor %q not inspectable: %v", ErrPathEscape, cur, err)
		}
		// 已存在的祖先组件: 解析符号链接后校验在根内
		resolved, err := filepath.EvalSymlinks(cur)
		if err != nil {
			return "", "", fmt.Errorf("%w: ancestor %q symlink resolution failed: %v", ErrPathEscape, cur, err)
		}
		resolved = filepath.Clean(resolved)
		if !withinRoot(shareRoot, resolved) {
			return "", "", fmt.Errorf("%w: ancestor %q escapes root (resolves to %q)", ErrPathEscape, cur, resolved)
		}
		if !fi.IsDir() {
			// Lstat 拿到的是链接本身; 若解析后是目录则放行, 否则父级不是目录。
			// ErrNotDir 是 ErrPathEscape 的包装(Unwrap→ErrPathEscape): 对只认
			// ErrPathEscape 的旧调用方语义不变(fail-closed), handler 可细分映射 400。
			rfi, err2 := os.Stat(resolved)
			if err2 != nil || !rfi.IsDir() {
				return "", "", NewNotDir(cur)
			}
		}
		cur = resolved
	}

	// 目标本身: 已存在且是符号链接时解析校验(防经链接打到根外)
	targetPath := filepath.Join(cur, targetName)
	if fi, err := os.Lstat(targetPath); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		resolved, err := filepath.EvalSymlinks(targetPath)
		if err == nil {
			resolved = filepath.Clean(resolved)
			if !withinRoot(shareRoot, resolved) {
				return "", "", fmt.Errorf("%w: target symlink escapes root: %q -> %q", ErrPathEscape, userPath, resolved)
			}
		}
		// 解析失败(断链)不拒绝: 操作作用于链接本身, rename/delete 语义安全
	}

	return cur, targetName, nil
}

// ErrParentMissing 写操作目标的父目录链上有缺失层级。
var ErrParentMissing = errors.New("parent directory missing")