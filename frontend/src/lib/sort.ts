// lib/sort.ts — Files 页排序纯逻辑(2026-12-26 fix/file-sort 轮抽取)。
//
// 抽取前排序比较器与 parseModTime 内联在 pages/Files.tsx, 无法单测。本轮修
// 三个缺陷并抽成纯函数, 由 frontend/tests/sort-test.cjs(回归组18)覆盖:
//   ① 并列项(同时间/同大小)无次级排序: cmp=0 落到 JS 稳定排序的"保持输入序",
//      输入序=API 的 readdir 序(任意), 于是同 mtime 的 "2026-08-30…" 与
//      "2026-12-21…" 谁前谁后全凭运气, 视觉上像乱序。现在并列一律以名称
//      回退, 且次级方向与主方向一致(主↑→名称↑; 主↓→名称↓)——日期前缀
//      文件名在同时间降序下自然呈现 12 月在 08 月前, 符合时间序直觉。
//   ② "缺失时间排最后"曾被方向翻转破坏: 旧实现对缺失方返回 cmp=±1 后,
//      末尾统一 -cmp 翻转降序, 导致 mod_time 降序时缺失项跳到文件列表最前。
//      现在缺失/零时间恒排最后, 与方向无关(提前 return 绕过翻转)。
//   ③ 表头缺 aria-sort 无障碍属性(在 Files.tsx 侧补齐, 与本文件排序状态同源)。
//
// 目录优先规则: 目录恒分组置顶, 与排序方向无关(与 Explorer/Finder 等主流
// 文件管理器惯例一致, 属"合理"保留项); 目录组内部仍按当前键+方向排序
// (目录无 mod_time, 落入名称回退)。
//
// 时间解析口径: parseModTime 同时供排序与 formatDate 显示使用(同源),
// 显示与排序基准一致; 数值(毫秒时间戳)比较而非字符串比较, 时区偏移
// 不同的 ISO 串也能正确排序。

export type SortKey = 'name' | 'size' | 'mod_time'
export type SortDir = 'asc' | 'desc'

// 与 api.ts 的 FileEntry 结构兼容; 泛型保持传入元素的完整类型。
export interface SortableEntry {
  name: string
  size: number
  mod_time: string | null
  is_dir: boolean
}

// parseModTime: 把 mod_time 解析成有效时间戳(毫秒); null/空/非法/年份<=1970 返回 null。
// 后端 ListDir 对目录/符号链接返回 mod_time=null(零时间已被后端指针语义挡掉),
// 本函数是前端最后一道防线: 即便旧后端/其他源发来 0001-01-01..., 年份<=1970
// 也判为缺失。formatDate 显示与 mod_time 排序共用, 保证不产生 NaN、排序稳定。
export function parseModTime(iso: string | null): number | null {
  if (!iso) return null
  const t = new Date(iso).getTime()
  if (Number.isNaN(t)) return null
  if (new Date(t).getUTCFullYear() <= 1970) return null
  return t
}

// nextSortState: 表头点击 → 新排序状态。同列翻转方向; 换列重置为升序。
// 纯函数, 回归组18 直接断言"切换列头状态正确"; Files.tsx 的 toggleSort 只做接线。
export function nextSortState(
  curKey: SortKey,
  curDir: SortDir,
  clicked: SortKey,
): { key: SortKey; dir: SortDir } {
  if (curKey === clicked) return { key: clicked, dir: curDir === 'asc' ? 'desc' : 'asc' }
  return { key: clicked, dir: 'asc' }
}

// sortEntries: 返回新数组, 不改传入数组。比较器语义见文件头注释①②③。
export function sortEntries<T extends SortableEntry>(entries: T[], key: SortKey, dir: SortDir): T[] {
  const sign = dir === 'asc' ? 1 : -1
  // 次级排序: 名称, 方向与主方向一致(文件头①)。localeCompare 返回小整数,
  // 乘 sign 只翻方向不改量级; 负号法保证严格反自反(a,b 与 b,a 结论相反)。
  const byName = (a: T, b: T): number => a.name.localeCompare(b.name) * sign
  return [...entries].sort((a, b): number => {
    // 目录优先: 固定规则, 不受方向影响(文件头③)
    if (a.is_dir !== b.is_dir) return a.is_dir ? -1 : 1
    if (key === 'name') {
      // 同目录内名称唯一, 无并列
      return byName(a, b)
    }
    if (key === 'size') {
      const c = (a.size - b.size) * sign
      return c !== 0 ? c : byName(a, b)
    }
    // key === 'mod_time'
    const ta = parseModTime(a.mod_time)
    const tb = parseModTime(b.mod_time)
    if (ta === null || tb === null) {
      // 双缺失(目录 vs 目录 / 缺失 vs 缺失): 名称回退, 方向与主一致
      if (ta === null && tb === null) return byName(a, b)
      // 单侧缺失: 缺失恒排最后 — 提前 return 绕过方向翻转(文件头②)
      return ta === null ? 1 : -1
    }
    const c = (ta - tb) * sign
    return c !== 0 ? c : byName(a, b)
  })
}
