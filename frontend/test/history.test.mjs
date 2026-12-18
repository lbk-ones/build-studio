import assert from 'node:assert/strict'
import { test } from 'node:test'
import { setImmediate } from 'node:timers/promises'
import { effectScope, ref } from 'vue'
import { filterArtifactGroups } from '../src/artifactSearch.ts'
import { useExecutionLog } from '../src/executionLog.ts'
import { useProjectGroups } from '../src/projectGroups.ts'

test('单个项目也能切换独立流水线和已移除项目的分组', () => {
  const grouped = ref(true)
  const selection = ref('')
  const counts = ref({ p: 2 })
  const overview = ref({ projects: [{ id: 'p', name: '服务' }] })
  const { projects, selected, showProjects, groupId } = useProjectGroups(overview, grouped, selection, counts, '其他')
  assert.equal(showProjects.value, false)
  counts.value = { p: 2, 'pipeline-1': 3, removed: 4 }
  assert.equal(showProjects.value, true)
  assert.deepEqual(projects.value.map(p => [p.id, p.count]), [['', 9], ['p', 2], ['other', 7]])
  assert.equal(selected.value, '')
  selection.value = 'other'
  assert.equal(selected.value, 'other')
  assert.equal(groupId('pipeline-1'), selected.value)
  assert.equal(groupId('removed'), selected.value)
  grouped.value = false
  assert.equal(selected.value, '')
  grouped.value = true
  counts.value = { p: 2 }
  assert.equal(selected.value, '')
  assert.equal(showProjects.value, false)
})

test('搜索制品时仅统计命中的文件，清空后保留原有分组和汇总', () => {
  const items = [
    { name: 'a.zip', relativePath: '001/files/a.zip', sha256: '012345', size: 4, createdAt: '2026-03-02' },
    { name: 'b.txt', relativePath: '002/files/dist/b.txt', sha256: 'ab89cd', size: 8, createdAt: '2026-03-01' },
  ]
  const groups = [{
    projectName: '应用', pipeline: 'Release', number: 12, tag: { code: 'PRD' },
    items, size: 12, createdAt: items[0].createdAt,
  }]
  for (const keyword of [' b.TXT ', 'dist/', 'AB89']) {
    const [result] = filterArtifactGroups(groups, keyword)
    assert.deepEqual(result.items, [items[1]])
    assert.equal(result.size, 8)
    assert.equal(result.createdAt, items[1].createdAt)
  }
  for (const keyword of ['应用', 'release', 'prd', '#12', '  ']) {
    assert.deepEqual(filterArtifactGroups(groups, keyword), groups)
  }
  assert.deepEqual(filterArtifactGroups(groups, '#1'), [])
  assert.deepEqual(filterArtifactGroups(groups, 'missing'), [])
  assert.equal(groups[0].items.length, 2)
  assert.equal(groups[0].size, 12)
})

function follow(t, id, active, read) {
  t.mock.timers.enable({ apis: ['setTimeout'] })
  const scope = effectScope()
  t.after(() => scope.stop())
  return scope.run(() => useExecutionLog(id, active, read))
}

test('结束后继续读完超过八页的日志，到达末尾后停止轮询', async t => {
  let reads = 0
  const { logs } = follow(t, ref('run'), ref(false), async (_, offset) => {
    reads++
    return { offset: offset + 1, size: 10, text: String(offset) }
  })
  await setImmediate()
  t.mock.timers.tick(1)
  await setImmediate()
  assert.equal(logs.value, '0123456789')
  t.mock.timers.tick(5000)
  assert.equal(reads, 10)
})

test('任务结束时从最后已读字节补齐日志，忽略旧请求的延迟返回', async t => {
  const active = ref(true)
  const slow = Promise.withResolvers()
  const offsets = []
  const { logs } = follow(t, ref('run'), active, async (_, offset) => {
    offsets.push(offset)
    if (!offset) return { offset: 3, size: 3, text: '始' }
    if (active.value) return slow.promise
    return { offset: 6, size: 6, text: '终' }
  })
  await setImmediate()
  t.mock.timers.tick(550)
  active.value = false
  await setImmediate()
  slow.resolve({ offset: 6, size: 6, text: '旧' })
  await setImmediate()
  t.mock.timers.tick(550)
  assert.deepEqual(offsets, [0, 3, 3])
  assert.equal(logs.value, '始终')
})

test('切换记录后立即读取新日志，重试成功后清除错误', async t => {
  const id = ref('old')
  const slow = Promise.withResolvers()
  let attempts = 0
  const { logs, error, retry } = follow(t, id, ref(false), async selected => {
    if (selected === 'old') return slow.promise
    if (!attempts++) throw new Error('读取失败')
    return { offset: 3, size: 3, text: 'new' }
  })
  id.value = 'new'
  await setImmediate()
  assert.equal(error.value, '读取失败')
  retry()
  await setImmediate()
  slow.resolve({ offset: 3, size: 3, text: 'old' })
  await setImmediate()
  assert.equal(error.value, '')
  assert.equal(logs.value, 'new')
})
