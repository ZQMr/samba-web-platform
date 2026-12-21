// 组13: computeStats 纯函数断言 — esbuild 打包后运行(node tests/stats-test.cjs)。
// 输出契约: 每用例一行 "OK <用例名>" / "FAIL <用例名> :: <原因>",
// 回归脚本逐行转 PASS/FAIL 计入汇总; 末尾 SUBTOTAL 行供人工核对。
'use strict'
const assert = require('assert')
const { computeStats } = require('/tmp/stats.cjs')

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
function su(total, used, free, pool) {
  const u = { total_bytes: total, used_bytes: used, free_bytes: free }
  if (pool) u.pool_key = pool
  return u
}
function sh(id, online, usage, storagePool) {
  const s = { share_id: id, name: id, mount_point: '/m/' + id, read_only: false, online: online, can_write: true }
  if (usage !== null && usage !== undefined) s.disk_usage = usage
  if (storagePool) s.storage_pool = storagePool
  return s
}

t('同一 pool_key 多共享只计一次', () => {
  const r = computeStats([
    sh('a', true, su(100, 40, 60, 'p1')),
    sh('b', true, su(100, 40, 60, 'p1')),
    sh('c', true, su(100, 40, 60, 'p1')),
  ])
  assert.strictEqual(r.total, 100)
  assert.strictEqual(r.used, 40)
  assert.strictEqual(r.free, 60)
  assert.strictEqual(r.pools, 1)
  assert.strictEqual(r.hasUsage, true)
  assert.strictEqual(r.online, 3)
})

t('不同 pool_key 正常相加', () => {
  const r = computeStats([
    sh('a', true, su(100, 40, 60, 'p1')),
    sh('b', true, su(200, 80, 120, 'p2')),
    sh('c', true, su(50, 10, 40, 'p3')),
  ])
  assert.strictEqual(r.total, 350)
  assert.strictEqual(r.used, 130)
  assert.strictEqual(r.free, 220)
  assert.strictEqual(r.pools, 3)
})

t('无标识共享各自独立计入', () => {
  const r = computeStats([
    sh('a', true, su(100, 40, 60)),
    sh('b', true, su(100, 40, 60)),
  ])
  assert.strictEqual(r.total, 200)
  assert.strictEqual(r.pools, 2)
})

t('disk_usage null 跳过不崩溃', () => {
  const r = computeStats([
    sh('a', false, null),
    sh('b', true, su(100, 40, 60, 'p1')),
  ])
  assert.strictEqual(r.total, 100)
  assert.strictEqual(r.online, 1)
  assert.strictEqual(r.hasUsage, true)
})

t('零容量与 NaN 容错不出 NaN', () => {
  const zero = computeStats([sh('a', true, su(0, 0, 0, 'p1'))])
  assert.strictEqual(zero.hasUsage, false)
  assert.strictEqual(zero.total, 0)
  const nan = computeStats([sh('a', true, su(Number.NaN, 10, 5, 'p1'))])
  assert.strictEqual(nan.hasUsage, false)
  const mixed = computeStats([
    sh('a', true, su(0, 0, 0)),
    sh('b', true, su(Number.NaN, Number.NaN, Number.NaN, 'p2')),
    sh('c', true, su(100, Number.NaN, 30, 'p3')),
  ])
  assert.strictEqual(mixed.hasUsage, true)
  assert.strictEqual(mixed.total, 100)
  assert.strictEqual(mixed.used, 0)
  assert(Number.isFinite(mixed.used) && Number.isFinite(mixed.free))
})

t('在线计数与容量去重相互独立', () => {
  const r = computeStats([
    sh('a', true, su(100, 40, 60, 'p1')),
    sh('b', true, su(100, 40, 60, 'p1')),
    sh('c', true, su(100, 40, 60, 'p1')),
    sh('d', false, null),
  ])
  assert.strictEqual(r.online, 3)
  assert.strictEqual(r.total, 100)
})

t('storage_pool 兜底分组(pool_key 缺失时)', () => {
  const r = computeStats([
    sh('a', true, su(100, 40, 60), 'sp1'),
    sh('b', true, su(100, 40, 60), 'sp1'),
    sh('c', true, su(200, 80, 120), 'sp2'),
  ])
  assert.strictEqual(r.total, 300)
  assert.strictEqual(r.pools, 2)
})

t('同池取列表序首条值(确定性)', () => {
  const r = computeStats([
    sh('a', true, su(100, 40, 60, 'p1')),
    sh('b', true, su(999, 999, 999, 'p1')),
  ])
  assert.strictEqual(r.total, 100)
  assert.strictEqual(r.used, 40)
})

console.log('SUBTOTAL pass=' + pass + ' fail=' + fail)
process.exit(fail === 0 ? 0 : 1)
