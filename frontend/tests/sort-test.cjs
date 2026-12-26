// 组18: Files 页排序纯函数断言 — esbuild 打包后运行(node tests/sort-test.cjs)。
// 输出契约: 每用例一行 "OK <用例名>" / "FAIL <用例名> :: <原因>",
// 回归脚本逐行转 PASS/FAIL 计入汇总; 末尾 SUBTOTAL 行供人工核对。
// 覆盖(老大 2026-12-26 令): 名称/大小/时间升降序; 同时间并列项次级顺序;
// 缺失时间兜底; 切换列头状态; 目录优先; 不改输入; 大目录冒烟。
'use strict'
const assert = require('assert')
const { parseModTime, sortEntries, nextSortState } = require('/tmp/sort.cjs')

let pass = 0
let fail = 0
function t(name, fn) {
  try {
    fn()
    pass += 1
    console.log('OK ' + name)
  } catch (e) {
    fail += 1
    console.log('FAIL ' + name + ' :: ' + (e && e.message ? e.message : String(e)))
  }
}
// 条目工厂: 默认文件/真实时间; mt 传 null 模拟目录或符号链接的缺失时间
function f(name, opts) {
  const o = opts || {}
  return {
    name: name,
    size: o.size !== undefined ? o.size : 100,
    mod_time: o.mt !== undefined ? o.mt : '2026-12-22T00:04:53.649+08:00',
    is_dir: !!o.dir,
  }
}
function names(list) {
  return list.map(function (e) { return e.name })
}

t('名称升序: 目录置顶在前, 文件按名称 A→Z', function () {
  const input = [f('banana'), f('cherry-dir', { dir: true }), f('apple')]
  assert.deepStrictEqual(names(sortEntries(input, 'name', 'asc')), ['cherry-dir', 'apple', 'banana'])
})

t('名称降序: 目录仍置顶, 文件按名称 Z→A', function () {
  const input = [f('banana'), f('cherry-dir', { dir: true }), f('apple')]
  assert.deepStrictEqual(names(sortEntries(input, 'name', 'desc')), ['cherry-dir', 'banana', 'apple'])
})

t('大小升序/降序: 数值比较, 目录置顶', function () {
  const sz = [f('big', { size: 900 }), f('small', { size: 10 }), f('mid', { size: 500 }), f('d', { dir: true, size: 0 })]
  assert.deepStrictEqual(names(sortEntries(sz, 'size', 'asc')), ['d', 'small', 'mid', 'big'])
  assert.deepStrictEqual(names(sortEntries(sz, 'size', 'desc')), ['d', 'big', 'mid', 'small'])
})

t('同大小并列: 次级按名称, 方向与主方向一致', function () {
  const tie = [f('zeta', { size: 100 }), f('alpha', { size: 100 })]
  assert.deepStrictEqual(names(sortEntries(tie, 'size', 'asc')), ['alpha', 'zeta'])
  assert.deepStrictEqual(names(sortEntries(tie, 'size', 'desc')), ['zeta', 'alpha'])
})

t('时间升/降序: 毫秒数值比较而非字符串(时区偏移判别夹具)', function () {
  // A = 2026-06-01T12:00:00+08:00 = 04:00Z; B = 2026-06-01T05:00:00Z = 05:00Z
  // 字符串序 B < A("…T0…" < "…T1…"), 时间序 A < B — 只有数值解析排得对
  const A = f('A-offset', { mt: '2026-06-01T12:00:00+08:00' })
  const B = f('B-utc', { mt: '2026-06-01T05:00:00Z' })
  assert(parseModTime(A.mod_time) < parseModTime(B.mod_time), 'parseModTime 应识别 A 早于 B')
  assert.deepStrictEqual(names(sortEntries([B, A], 'mod_time', 'asc')), ['A-offset', 'B-utc'])
  assert.deepStrictEqual(names(sortEntries([B, A], 'mod_time', 'desc')), ['B-utc', 'A-offset'])
})

t('同时间并列(game 真实夹具): 主降序→名称降序, 12-21 在 08-30 前', function () {
  // 截图原案: 两个 38G 录像同 size 同纳秒级 mtime, 旧实现 cmp=0 落 readdir 任意序
  const MT = '2026-12-22T00:04:53.649+08:00'
  const aug = f('2026-08-30 21-15-32.mp4', { mt: MT, size: 38227887670 })
  const dec = f('2026-12-21 22-14-30.mp4', { mt: MT, size: 38227887670 })
  assert.deepStrictEqual(
    names(sortEntries([aug, dec], 'mod_time', 'desc')),
    ['2026-12-21 22-14-30.mp4', '2026-08-30 21-15-32.mp4'],
    '主降序时次级名称应降序: 12-21 前, 08-30 后')
  assert.deepStrictEqual(
    names(sortEntries([aug, dec], 'mod_time', 'asc')),
    ['2026-08-30 21-15-32.mp4', '2026-12-21 22-14-30.mp4'],
    '主升序时次级名称应升序: 08-30 前, 12-21 后')
})

t('缺失时间恒排最后: null/零时间/非法串/空串, 与方向无关', function () {
  const real = f('real.mp4', { mt: '2026-12-25T10:00:00+08:00' })
  const nulls = [
    f('n-null', { mt: null }),
    f('n-zero', { mt: '0001-01-01T00:00:00Z' }),
    f('n-bad', { mt: 'garbage!!' }),
    f('n-empty', { mt: '' }),
  ]
  for (const n of nulls) {
    assert.deepStrictEqual(names(sortEntries([n, real], 'mod_time', 'asc')), ['real.mp4', n.name], 'asc 缺失应最后: ' + n.name)
    assert.deepStrictEqual(names(sortEntries([n, real], 'mod_time', 'desc')), ['real.mp4', n.name], 'desc 缺失也应最后(旧实现在此翻到最前): ' + n.name)
  }
})

t('缺失项彼此之间: 按名称回退, 方向与主方向一致', function () {
  const a1 = f('bbb-missing', { mt: null })
  const a2 = f('aaa-missing', { mt: null })
  assert.deepStrictEqual(names(sortEntries([a1, a2], 'mod_time', 'asc')), ['aaa-missing', 'bbb-missing'])
  assert.deepStrictEqual(names(sortEntries([a1, a2], 'mod_time', 'desc')), ['bbb-missing', 'aaa-missing'])
})

t('目录组: 恒置顶(双向), 组内按名称同方向', function () {
  const dirs = [f('zz-dir', { dir: true, mt: null }), f('aa-dir', { dir: true, mt: null })]
  const files = [f('mm.mp4', { mt: '2026-12-20T00:00:00+08:00' }), f('bb.mp4', { mt: '2026-12-26T00:00:00+08:00' })]
  const asc = sortEntries(files.concat(dirs), 'mod_time', 'asc')
  assert.deepStrictEqual(names(asc), ['aa-dir', 'zz-dir', 'mm.mp4', 'bb.mp4'])
  const desc = sortEntries(files.concat(dirs), 'mod_time', 'desc')
  assert.deepStrictEqual(names(desc), ['zz-dir', 'aa-dir', 'bb.mp4', 'mm.mp4'])
})

t('符号链接形态文件(is_dir=false+mt=null): 降序也恒最后(bug②回归锚)', function () {
  const link = f('link.mp4', { mt: null })
  const real = f('real.mp4', { mt: '2026-12-20T00:00:00+08:00' })
  assert.deepStrictEqual(names(sortEntries([link, real], 'mod_time', 'desc')), ['real.mp4', 'link.mp4'])
  assert.deepStrictEqual(names(sortEntries([real, link], 'mod_time', 'asc')), ['real.mp4', 'link.mp4'])
})

t('nextSortState: 同列翻方向, 换列重置升序, 三键全覆盖', function () {
  assert.deepStrictEqual(nextSortState('name', 'asc', 'name'), { key: 'name', dir: 'desc' })
  assert.deepStrictEqual(nextSortState('name', 'desc', 'name'), { key: 'name', dir: 'asc' })
  assert.deepStrictEqual(nextSortState('size', 'desc', 'size'), { key: 'size', dir: 'asc' })
  assert.deepStrictEqual(nextSortState('mod_time', 'desc', 'mod_time'), { key: 'mod_time', dir: 'asc' })
  assert.deepStrictEqual(nextSortState('name', 'desc', 'size'), { key: 'size', dir: 'asc' })
  assert.deepStrictEqual(nextSortState('size', 'asc', 'mod_time'), { key: 'mod_time', dir: 'asc' })
  assert.deepStrictEqual(nextSortState('mod_time', 'asc', 'name'), { key: 'name', dir: 'asc' })
})

t('排序不改输入数组 + 结果确定(同输入两次排序输出一致)', function () {
  const mixed = [
    f('x', { mt: null, dir: true }),
    f('y', { size: 5, mt: '2026-01-02T00:00:00Z' }),
    f('z', { size: 5, mt: '2026-01-02T00:00:00Z' }),
    f('w', { mt: 'bad' }),
    f('v', { size: 9 }),
  ]
  const snapshot = JSON.stringify(mixed)
  const r1 = sortEntries(mixed, 'mod_time', 'desc')
  const r2 = sortEntries(mixed, 'mod_time', 'desc')
  assert.strictEqual(JSON.stringify(mixed), snapshot, '输入数组不得被修改')
  assert.deepStrictEqual(names(r1), names(r2), '同输入两次排序结果必须一致')
  assert.deepStrictEqual(names(sortEntries(mixed, 'size', 'asc')), names(sortEntries(mixed, 'size', 'asc')))
})

t('parseModTime 边界: 年份<=1970 判缺失, 合法 ISO 返回毫秒值', function () {
  assert.strictEqual(parseModTime(null), null)
  assert.strictEqual(parseModTime('0001-01-01T00:00:00Z'), null)
  assert.strictEqual(parseModTime('1970-01-01T00:00:01Z'), null, '1970 当年也判缺失(<=1970)')
  assert.strictEqual(parseModTime('2026-12-26T00:00:00Z'), Date.UTC(2026, 11, 26))
  assert.strictEqual(typeof parseModTime('2026-06-01T12:00:00+08:00'), 'number')
})

t('大目录冒烟: 500 条混合 × 6 键向组合, 无异常/幂等/目录置顶不变量', function () {
  const many = []
  for (let i = 0; i < 500; i++) {
    const isDir = i % 17 === 0
    many.push(f('e' + String(i).padStart(3, '0') + (isDir ? '-dir' : '.bin'), {
      dir: isDir,
      size: (i * 37) % 1000,
      mt: i % 11 === 0 ? null : new Date(Date.UTC(2026, 0, 1 + (i % 300), i % 24)).toISOString(),
    }))
  }
  const keys = ['name', 'size', 'mod_time']
  for (const k of keys) {
    for (const d of ['asc', 'desc']) {
      const out = sortEntries(many, k, d)
      assert.strictEqual(out.length, 500, k + '/' + d + ' 条数不变')
      assert.deepStrictEqual(names(sortEntries(out, k, d)), names(out), k + '/' + d + ' 幂等')
      let seenFile = false
      for (const e of out) {
        if (!e.is_dir) seenFile = true
        else assert(!seenFile, k + '/' + d + ' 目录不得出现在文件之后')
      }
    }
  }
})

console.log('SUBTOTAL pass=' + pass + ' fail=' + fail)
process.exit(fail === 0 ? 0 : 1)
