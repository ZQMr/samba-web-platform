// searchservice.go — 文件/目录名搜索服务(2026-12-21 新增, feat/file-search)。
//
// 设计契约(任务书: 安全限流版, 不引入索引服务):
//   - 实时有限扫描: 不建索引、无后台全盘扫描任务、零外部搜索服务/新依赖;
//   - 硬限制四件套: 全局超时(SearchTimeout) + 最大扫描条目(SearchMaxEntries,
//     跨共享全局计数) + 最大深度(SearchMaxDepth) + 结果上限(调用方 limit,
//     封顶 SearchMaxLimit)。任一限制触达即停止扫描, 返回已找到的部分结果并
//     标记 truncated=true — 绝不 500、绝不无限 hang;
//   - 权限与浏览同源: 全局搜索只遍历 RBAC ListAccessibleShares 有读权限的
//     共享; 扫描中每目录条目按目录级 ACL(UserACLs → entryVisible/WithinACL)
//     内存过滤(未授权子树整体不扫、不可见), 每个命中再经 ResolveUserAccess
//     权威复核(fail-closed: 出错或无读权限一律静默丢弃);
//   - 路径安全: 每个被扫描目录都重新过 fsafe.ResolvePath; 符号链接不跟随
//     扩展(防环/防逃逸), 命中的链接经 ResolvePath+Stat 校验(逃逸/断链跳过);
//   - 强制排除: .trash 与 ..swp-tmp- 前缀条目及其全部子内容(与 ListDir
//     同语义, 回收站实体与上传半成品永不出现在搜索结果);
//   - 离线共享不扫描: IsOnline=false 直接跳过 — 僵死 CIFS 挂载上 ReadDir
//     会 hang 在内核态(context 都救不了), 宁可跳过不拖死服务;
//   - 并发上限: 最多 searchWorkers 个共享并行扫描(默认 2), 共享状态互斥锁
//     保护, 绝不为每次搜索启动无上限 goroutine。
package service

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/lang/samba-web-platform/backend/internal/fsafe"
	"github.com/lang/samba-web-platform/backend/internal/model"
)

// 扫描硬限制(任务书区间: 超时 3~5s / 条目 5000~10000 / 深度 8~12 / 结果 100~200)。
const (
	// SearchTimeout 单次搜索的全局扫描超时: 触达即停, 返回部分结果(truncated)。
	SearchTimeout = 4 * time.Second
	// SearchMaxEntries 单次搜索跨全部共享累计扫描的目录条目上限(全局共享计数)。
	SearchMaxEntries = 8000
	// SearchMaxDepth 最大目录深度(根=0): 深度 <SearchMaxDepth 的目录会被展开,
	// 其子条目(最深深度 SearchMaxDepth)可命中; 深度触顶的目录不再下探。
	SearchMaxDepth = 10
	// SearchMaxLimit 结果条数上限(handler 参数校验的封顶值)。
	SearchMaxLimit = 200
	// SearchDefaultLimit limit 参数缺省时的默认结果条数。
	SearchDefaultLimit = 50
	// SearchQueryMaxLen 关键字去首尾空格后的长度上限(按 rune 计)。
	SearchQueryMaxLen = 100

	// searchWorkers 最多并行扫描的共享数(CIFS 保护: 轻并发且封顶)。
	searchWorkers = 2
)

// 搜索错误(handler 映射状态码: ErrInvalid* → 400, ErrShareDenied → 403)。
var (
	// ErrInvalidQuery 关键字为空或超过 SearchQueryMaxLen。
	ErrInvalidQuery = errors.New("invalid search query")
	// ErrInvalidLimit limit 不在 1..SearchMaxLimit 区间。
	ErrInvalidLimit = errors.New("invalid search limit")
	// ErrShareDenied 指定的 share_id 不存在或用户无读权限 — 两种情况统一
	// 返回同一错误(不区分"不存在"与"无权限", 防存在性探测)。
	ErrShareDenied = errors.New("share denied")
)

// SearchHit 单条搜索命中。Path 是共享内相对路径(不带前导斜杠),
// 绝不返回绝对挂载路径(任务书契约)。
type SearchHit struct {
	ShareID   string    `json:"share_id"`
	ShareName string    `json:"share_name"`
	Path      string    `json:"path"`
	Name      string    `json:"name"`
	Size      int64     `json:"size"`
	ModTime   time.Time `json:"mod_time"`
	IsDir     bool      `json:"is_dir"`
	CanWrite  bool      `json:"can_write"`
}

// SearchResponse 搜索响应(字段与任务书响应示例一一对应)。
// Results 恒序列化为 JSON 数组(空时也是 [] 不是 null — 前端 for..of null
// 直接 TypeError 的教训, 见 skill 吞错双联坑①)。
type SearchResponse struct {
	Query     string      `json:"query"`
	ShareID   string      `json:"share_id"` // 回显请求参数(空 = 全局搜索)
	Results   []SearchHit `json:"results"`
	Truncated bool        `json:"truncated"` // true = 触达超时/条目/深度/结果任一上限, 结果不完整
	Scanned   int         `json:"scanned"`   // 实际扫描过的目录条目数(不含被排除项)
}

// searchShareSource 共享元数据来源(*repository.ShareRepo 满足)。
type searchShareSource interface {
	ListActive() ([]model.Share, error)
}

// searchACLSource 权限/ACL 解析来源(*RBACService 满足)。
// fail-closed 契约随 RBACService: 任何一环出错 = 无权限, 绝不当放行。
type searchACLSource interface {
	ListAccessibleShares(userID string) ([]model.RoleShareAccess, error)
	UserACLs(userID, shareID string) ([]string, error)
	ResolveUserAccess(userID, shareID, userPath string) (canRead, canWrite bool, err error)
}

// searchOnlineChecker 挂载活性探测来源(*operator.Mounter 满足,
// TTL 缓存 + singleflight + 3s 超时, 绝不裸调 statfs)。
type searchOnlineChecker interface {
	IsOnline(ctx context.Context, sh model.Share) bool
}

// SearchService 文件名搜索(实时有限扫描, 无索引、无后台任务)。
type SearchService struct {
	shares searchShareSource
	acl    searchACLSource
	online searchOnlineChecker
}

// NewSearchService 创建搜索服务。三个依赖全部接口化(生产注入
// *repository.ShareRepo / *RBACService / *operator.Mounter)。
func NewSearchService(shares searchShareSource, acl searchACLSource, online searchOnlineChecker) *SearchService {
	return &SearchService{shares: shares, acl: acl, online: online}
}

// searchCollector 跨共享共享的扫描状态(互斥锁保护; 结果上限触达用
// atomic 布尔让各 worker 在条目循环顶部快速退出)。
type searchCollector struct {
	mu        sync.Mutex
	results   []SearchHit
	scanned   int
	truncated bool
	limit     int
	stopped   atomic.Bool
}

func newSearchCollector(limit int) *searchCollector {
	return &searchCollector{results: []SearchHit{}, limit: limit}
}

// add 追加一条命中(results 初始化为空切片, 永不为 nil)。
func (c *searchCollector) add(h SearchHit) {
	c.mu.Lock()
	c.results = append(c.results, h)
	c.mu.Unlock()
}

// addScanned 累计扫描条目数。
func (c *searchCollector) addScanned(n int) {
	c.mu.Lock()
	c.scanned += n
	c.mu.Unlock()
}

// markTruncated 标记结果不完整(超时/条目上限/深度上限共用)。
func (c *searchCollector) markTruncated() {
	c.mu.Lock()
	c.truncated = true
	c.mu.Unlock()
}

// hitLimit 结果是否已达上限(达到即停止扫描, truncated 由调用方标记)。
func (c *searchCollector) hitLimit() bool {
	c.mu.Lock()
	n := len(c.results)
	c.mu.Unlock()
	return n >= c.limit
}

// snapshot 收敛扫描状态(排序/截断判定在 Search 收尾统一做)。
func (c *searchCollector) snapshot() ([]SearchHit, int, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]SearchHit, len(c.results))
	copy(out, c.results)
	return out, c.scanned, c.truncated
}

// Search 执行一次文件名搜索。
// userID 发起用户; query 关键字(去空格后 1~SearchQueryMaxLen rune);
// shareID 为空 = 跨用户可读共享全局搜索, 非空 = 只搜该共享(无权限/不存在
// 统一 ErrShareDenied); limit 结果上限(1..SearchMaxLimit)。
func (s *SearchService) Search(ctx context.Context, userID, query, shareID string, limit int) (*SearchResponse, error) {
	q := strings.TrimSpace(query)
	if utf8.RuneCountInString(q) < 1 || utf8.RuneCountInString(q) > SearchQueryMaxLen {
		return nil, ErrInvalidQuery
	}
	if limit < 1 || limit > SearchMaxLimit {
		return nil, ErrInvalidLimit
	}

	// 1. 用户可读共享集合(RBAC 角色链, fail-closed; 出错向上传播 → 500)
	access, err := s.acl.ListAccessibleShares(userID)
	if err != nil {
		return nil, fmt.Errorf("search: list accessible shares: %w", err)
	}
	readable := make(map[string]bool, len(access))
	for _, a := range access {
		if a.CanRead {
			readable[a.ShareID] = true
		}
	}

	// 2. active 共享 ∩ 可读集合 = 扫描目标。指定 share_id 不在集合内
	// (不存在或无读权限) → 统一 ErrShareDenied, 不泄露存在性差异。
	all, err := s.shares.ListActive()
	if err != nil {
		return nil, fmt.Errorf("search: list shares: %w", err)
	}
	targets := make([]model.Share, 0, len(all))
	for _, sh := range all {
		if !readable[sh.ShareID] {
			continue
		}
		if shareID != "" && sh.ShareID != shareID {
			continue
		}
		targets = append(targets, sh)
	}
	if shareID != "" && len(targets) == 0 {
		return nil, ErrShareDenied
	}

	// 3. 匹配模式准备: 大小写不敏感; 含 * 或 ? 走强制通配, 否则子串包含。
	// 通配实现是手写两指针回溯(globMatch), 无正则、无 ReDoS 面。
	patStr := strings.ToLower(q)
	isGlob := strings.ContainsAny(q, "*?")

	// 4. 全局超时上下文: 触达后各 worker 在目录/条目循环顶部尽快停止。
	sctx, cancel := context.WithTimeout(ctx, SearchTimeout)
	defer cancel()

	col := newSearchCollector(limit)
	sem := make(chan struct{}, searchWorkers)
	var wg sync.WaitGroup
	var aclErr error
	for _, sh := range targets {
		// 离线共享不扫描(僵死 CIFS 上 ReadDir hang 在内核态, context 救不了)。
		// IsOnline 带 TTL 缓存+singleflight+超时, 冷探测最多 3s/共享且受
		// sctx 约束(worker 启动后即让位给超时熔断)。
		if !s.online.IsOnline(sctx, sh) {
			continue
		}
		// 每共享一次 ACL 根集合(DB 查询, 与 ListDir 同源); 解析出错 →
		// 整体失败(fail-closed, 与 ListDir "resolve acls" 同语义), 取消
		// 并等已启动的 worker 收尾后返回。
		roots, err := s.acl.UserACLs(userID, sh.ShareID)
		if err != nil {
			aclErr = fmt.Errorf("search: resolve acls for %s: %w", sh.ShareID, err)
			cancel()
			break
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(sh model.Share, roots []string) {
			defer wg.Done()
			defer func() { <-sem }()
			s.walkShare(sctx, userID, sh, roots, patStr, isGlob, col)
		}(sh, roots)
	}
	wg.Wait()
	if aclErr != nil {
		return nil, aclErr
	}

	// 5. 收尾: 截断判定(worker 已标记的 + 收尾时上下文已超时的)+ 稳定排序。
	results, scanned, truncated := col.snapshot()
	if sctx.Err() != nil || ctx.Err() != nil {
		truncated = true
	}
	sort.SliceStable(results, func(i, j int) bool {
		a, b := results[i], results[j]
		if a.ShareID != b.ShareID {
			return a.ShareID < b.ShareID
		}
		if a.IsDir != b.IsDir {
			return a.IsDir // 目录优先
		}
		return a.Path < b.Path
	})
	return &SearchResponse{
		Query:     q,
		ShareID:   shareID,
		Results:   results,
		Truncated: truncated,
		Scanned:   scanned,
	}, nil
}

// walkNode BFS 扫描栈节点(rel = 共享内相对路径, 根 = ""; depth = 目录深度, 根 = 0)。
type walkNode struct {
	rel   string
	depth int
}

// pushDir 深度管控下探: 子目录深度触顶(SearchMaxDepth)时不再下探并标记
// truncated(更深处可能存在未扫到的匹配 — 诚实标记, 不假装完整)。
// 返回新栈切片(append 可能扩容重分配, 调用方必须用返回值回写 stack)。
func pushDir(stack []walkNode, node walkNode, relChild string, col *searchCollector) []walkNode {
	if node.depth+1 >= SearchMaxDepth {
		col.markTruncated()
		return stack
	}
	return append(stack, walkNode{rel: relChild, depth: node.depth + 1})
}

// walkShare 单共享 BFS 扫描(栈实现, 不用 filepath.WalkDir — 需要在每个
// 目录展开前检查超时/上限并支持 ACL 剪枝)。遍历失败(权限/断链/不可读)
// 跳过该条目/目录, 绝不中断整体。
func (s *SearchService) walkShare(ctx context.Context, userID string, sh model.Share, roots []string, patStr string, isGlob bool, col *searchCollector) {
	stack := []walkNode{{rel: "", depth: 0}}
	for len(stack) > 0 {
		// 熔断检查(每个目录展开前): 全局超时 / 结果上限 → 尽快停止
		if ctx.Err() != nil {
			col.markTruncated()
			return
		}
		if col.hitLimit() {
			col.markTruncated()
			return
		}
		node := stack[len(stack)-1]
		stack = stack[:len(stack)-1]

		// 每个被扫描目录重新过 fsafe.ResolvePath(不信任任何中间状态;
		// 防穿越/符号链接逃逸语义与浏览/下载通道完全一致)。
		absPath, err := fsafe.ResolvePath(sh.MountPoint, node.rel)
		if err != nil {
			continue // 目录不可解析(逃逸/损坏) — 跳过, 不中断
		}
		entries, err := os.ReadDir(absPath)
		if err != nil {
			continue // ENOENT/EACCES 等 — 跳过单目录, 不中断整体(任务书契约)
		}
		col.addScanned(len(entries))
		if col.scanOverflow() {
			col.markTruncated()
			return
		}

		for _, e := range entries {
			if col.stopped.Load() {
				break // 其他 worker 已把结果打满 — 本共享尽快收工
			}
			name := e.Name()
			// 强制排除: 回收站目录与上传合并临时名前缀(与 ListDir 同语义,
			// 其子内容随目录排除/前缀排除天然不可达)。
			if name == TrashDirName || strings.HasPrefix(name, tmpPrefix) {
				continue
			}
			relChild := joinRel(node.rel, name)
			// 目录级 ACL 内存过滤: 未授权兄弟条目直接不可见, 其子树整体
			// 不扫描(剪枝是安全的: 授权子树覆盖具有单调性, 未覆盖目录的
			// 后代不可能被任何授权根覆盖)。
			if len(roots) > 0 && !entryVisible(roots, relChild) {
				continue
			}

			matched := matchSearchName(patStr, isGlob, name)
			if !matched {
				// 未命中: 目录照常下探。符号链接目录(lstat IsDir=false)
				// 永不跟随扩展 — 防环防逃逸; 其真实路径自身会被正常扫到。
				if e.IsDir() {
					stack = pushDir(stack, node, relChild, col)
				}
				continue
			}

			// ---- 命中条目: 解析真实类型/大小/时间(延迟解析, 未命中不为
			// 符号链接浪费 CIFS 往返) ----
			realIsDir := e.IsDir()
			isLink := e.Type()&fs.ModeSymlink != 0
			var realInfo fs.FileInfo
			if isLink {
				// 符号链接: 过 fsafe.ResolvePath(EvalSymlinks+根内校验),
				// 逃逸/不可解析 → 跳过(任务书: 符号链接逃逸不返回);
				// 断链 Stat 失败 → 跳过。链接目录只作为命中展示, 不下探。
				resolved, err2 := fsafe.ResolvePath(sh.MountPoint, relChild)
				if err2 != nil {
					continue
				}
				st, err3 := os.Stat(resolved)
				if err3 != nil {
					continue
				}
				realIsDir = st.IsDir()
				if !realIsDir {
					realInfo = st
				}
			} else if !realIsDir {
				// 普通文件补 Size/ModTime; Info 失败不致命(保留零值继续,
				// 与 ListDir 同 treatment)。
				if info, err4 := e.Info(); err4 == nil {
					realInfo = info
				}
			}

			// 命中权威复核(任务书: 每个路径必须校验目录级 ACL):
			// ResolveUserAccess 按 (share, 相对路径) 走完整角色链+子树
			// 比对; 出错或无读权限 → fail-closed 静默丢弃。
			canRead, canWrite, err5 := s.acl.ResolveUserAccess(userID, sh.ShareID, relChild)
			if err5 != nil || !canRead {
				continue
			}

			hit := SearchHit{
				ShareID:   sh.ShareID,
				ShareName: sh.Name,
				Path:      relChild,
				Name:      name,
				IsDir:     realIsDir,
				CanWrite:  canWrite && !sh.ReadOnly,
			}
			if !realIsDir && realInfo != nil {
				hit.Size = realInfo.Size()
				hit.ModTime = realInfo.ModTime()
			}
			col.add(hit)
			if col.hitLimit() {
				col.stopped.Store(true)
				col.markTruncated()
				break
			}
			// 命中的真实目录继续下探(符号链接目录永不跟随)。
			if realIsDir && !isLink {
				stack = pushDir(stack, node, relChild, col)
			}
		}
	}
}

// scanOverflow 条目上限是否已触达(全局累计)。
func (c *searchCollector) scanOverflow() bool {
	c.mu.Lock()
	n := c.scanned
	c.mu.Unlock()
	return n >= SearchMaxEntries
}

// matchSearchName 大小写不敏感匹配: patStr 为已小写的关键字;
// isGlob=true 时 * 匹配任意序列(含空)、? 匹配任意单字符,
// 否则做子串包含。两端均已小写化。
func matchSearchName(patStr string, isGlob bool, name string) bool {
	lower := strings.ToLower(name)
	if !isGlob {
		return strings.Contains(lower, patStr)
	}
	return globMatch([]rune(patStr), []rune(lower))
}

// globMatch 手写通配匹配: 两指针 + 最后星号回溯, 最坏 O(len(pat)*len(name)),
// 无正则、无 ReDoS 面(任务书: 不得用复杂正则)。按 rune 匹配, 中文文件名
// 下 ? 不会撕开多字节字符。
func globMatch(pat, name []rune) bool {
	var p, n int
	star, starN := -1, -1
	for n < len(name) {
		switch {
		case p < len(pat) && pat[p] == '?':
			p++
			n++
		case p < len(pat) && pat[p] == name[n]:
			p++
			n++
		case p < len(pat) && pat[p] == '*':
			// 记录最后的星号位置, 失配时可回退让星号多吞一个字符
			star = p
			p++
			starN = n
		case star >= 0:
			p = star + 1
			starN++
			n = starN
		default:
			return false
		}
	}
	// 模式尾部剩余的 * 可匹配空串
	for p < len(pat) && pat[p] == '*' {
		p++
	}
	return p == len(pat)
}
