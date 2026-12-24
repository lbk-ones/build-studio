import assert from 'node:assert/strict'
import test from 'node:test'
import { setImmediate as settle } from 'node:timers/promises'
import { h, ref } from 'vue'
import { databaseComponent, mountClient } from '../test-support/database-client.mjs'
import { metric, snapshot, sparkline, summary } from '../src/database/redisMonitor.ts'

const result = {
  columns: ['node', 'instantaneous_ops_per_sec', 'used_memory', 'keyspace_hits', 'keyspace_misses',
    'connected_clients', 'keys', 'uptime_in_seconds', 'maxmemory'].map(name => ({ name })),
  rows: [
    ['primary-a', '20', '300', '90', '10', '4', '25', '1234', '0'],
    ['primary-b', '15', '400', '0', '10', '2', '34', '3456', '800'],
  ],
}

test('connection form saves Sentinel settings separately and resets them when switching to Cluster', async t => {
  const Dialog = await databaseComponent(t, 'ConnectionDialog', {
    '../components/Modal.vue': 'export default (_, { slots }) => [slots.default(), slots.footer()]',
    '../studio': 'export const api = {}, errorText = e => e.message, formatBytes = String',
    '@wailsio/runtime': 'export const Browser = {}',
    './api': `export const localDatabaseID = 'local', db = {
      drivers: async () => [{ id: 'redis@builtin', kind: 'builtin', engine: 'redis', installed: true, port: 6379 }],
      onProgress: () => () => {}, save: async settings => settings,
    }`,
  })
  const profile = { id: 'p', engine: 'redis', name: 'test', agentId: 'local', driverId: 'redis@builtin',
    host: 'localhost', port: 6379, database: '2', user: '', hasPassword: false }
  let saved
  const { all } = mountClient(t, () => h(Dialog, { profile, onSaved: settings => { saved = settings } }), app => {
    for (const name of ['button', 'checkbox', 'form', 'form-item', 'input', 'input-number', 'option', 'progress', 'radio', 'radio-group', 'select']) {
      app.component('el-' + name, (props, { slots }) => h('mock-' + name, props, slots.default?.()))
    }
  })
  await settle()
  const text = el => all(el).map(node => node.text).join('')
  const find = (name, label) => all().find(el => el.type === 'mock-' + name && (!label || text(el) === label))
  const field = label => all().find(el => el.type === 'mock-form-item' && el.props.label === label).children[0]
  const save = async () => { find('button', '保存').props.onClick(); await settle() }
  find('radio-group').props.onChange('sentinel')
  await settle()
  field('主节点名称（Master Name）').props['onUpdate:modelValue']('mymaster')
  find('checkbox', 'Sentinel 需要认证').props.onChange(true)
  await settle()
  field('Sentinel 密码').props['onUpdate:modelValue']('independent')
  await save()
  assert.equal(saved.profile.port, 26379)
  assert.deepEqual(saved.profile.options, { redisMode: 'sentinel', redisMaster: 'mymaster', sentinelAuth: 'true' })
  assert.equal(saved.sentinelPassword, 'independent')
  assert.equal(saved.password, '')
  find('radio-group').props.onChange('cluster')
  await settle()
  await save()
  assert.equal(saved.profile.database, '0')
  assert.equal(saved.profile.port, 6379)
  assert.deepEqual(saved.profile.options, { redisMode: 'cluster' })
  assert.equal(saved.sentinelPassword, undefined)
  assert.equal(profile.database, '2')
})

test('Redis monitoring sums primary metrics and weights hit rate by request count', () => {
  const frame = snapshot(result)
  const all = summary(frame, '')
  assert.equal(all.ops, 35)
  assert.equal(all.clients, 6)
  assert.equal(all.memory, 700)
  assert.equal(all.keys, 59)
  assert.equal(metric(all.hitRate, '%'), '81.82%')
  assert.equal(metric(all.evicted), '—')
  assert.equal(summary(frame, 'primary-a').hitRate, 90)
  assert.equal(summary(frame, 'primary-b').ops, 15)
  assert.doesNotMatch(sparkline([0, 0, NaN]), /NaN|Infinity/)
  assert.throws(() => snapshot({ ...result, truncated: true }), /不完整/)
  assert.throws(() => snapshot({ columns: [], rows: [] }), /INFO/)
})

test('monitor reads INFO only while mounted, pauses, and retains the last successful sample on error', async t => {
  const Monitor = await databaseComponent(t, 'RedisMonitor', {
    '../components/Modal.vue': 'export default (_, { slots }) => slots.default()',
    '../studio': 'export const errorText = e => e.message, formatBytes = n => n + " B"',
  })
  t.mock.timers.enable({ apis: ['setTimeout'] })
  const visible = ref(true), calls = []
  const request = async q => {
    calls.push(q)
    if (calls.length === 2) throw new Error('temporarily unavailable')
    return result
  }
  const { all, role } = mountClient(t, () => visible.value ? h(Monitor, { mode: 'cluster', name: 'test', request, busy: false }) : null)
  const text = el => all(el).map(node => node.text).join('')
  const button = label => all().find(el => el.type === 'button' && text(el) === label)
  await settle()
  assert.equal(calls.length, 1)
  assert.deepEqual([calls[0].action, calls[0].sql, calls[0].objectType], ['nativeRead', 'INFO', 'REDIS MONITOR'])
  assert.match(text(), /35 \/s/)
  button('暂停').props.onClick()
  await settle()
  t.mock.timers.tick(6000)
  assert.equal(calls.length, 1)
  button('继续').props.onClick()
  await settle()
  assert.equal(role('alert').length, 1)
  assert.match(text(), /35 \/s/)
  t.mock.timers.tick(5000)
  await settle()
  assert.equal(calls.length, 3)
  assert.equal(role('alert').length, 0)
  visible.value = false
  await settle()
  t.mock.timers.tick(10000)
  assert.equal(calls.length, 3)
})
