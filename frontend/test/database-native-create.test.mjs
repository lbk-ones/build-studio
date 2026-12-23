import test from 'node:test'
import assert from 'node:assert/strict'
import { getCurrentInstance, h, nextTick } from 'vue'
import { databaseComponent, mountClient } from '../test-support/database-client.mjs'
import { nativeCreateCommand } from '../src/database/nativeCreate.ts'
import { nativeStatement } from '../src/database/nativeCommands.ts'

const index = { engine: 'elasticsearch', catalog: '', sessionId: 'es', name: 'products', options: '' }
const collection = { engine: 'mongodb', catalog: 'archive', sessionId: 'm', name: 'events.2026', options: '' }

test('create commands preserve the selected namespace, optional mappings, and zero replicas', () => {
  assert.equal(nativeCreateCommand(index), 'PUT /products\n{}')
  const mappings = { properties: { name: { type: 'keyword' } } }
  const es = nativeCreateCommand({ ...index, name: '商品', shards: '2', replicas: '0', options: JSON.stringify(mappings) })
  assert.equal(es.split('\n')[0], 'PUT /' + encodeURIComponent('商品'))
  assert.deepEqual(JSON.parse(es.slice(es.indexOf('\n'))), {
    settings: { number_of_shards: 2, number_of_replicas: 0 }, mappings,
  })
  const mongo = nativeCreateCommand({ ...collection, options: '{"capped":true,"size":65536}' })
  assert.deepEqual(JSON.parse(mongo), { create: 'events.2026', capped: true, size: 65536, $db: 'archive' })
  assert.equal(Object.keys(JSON.parse(mongo))[0], 'create')
  for (const op of [index, collection]) assert.equal(nativeStatement(op.engine, nativeCreateCommand(op)).write, true)
})

test('invalid paths, option objects and attempts to override the chosen command or database are rejected', () => {
  for (const name of ['A', '-foo', '.data', '_cluster', 'a/b', 'a*', 'a?x', 'a#b', 'a%20b', 'a..b', '数'.repeat(86)])
    assert.throws(() => nativeCreateCommand({ ...index, name }), /索引/)
  for (const [key, value] of [['shards', '0'], ['replicas', '-1'], ['shards', '1.2']])
    assert.throws(() => nativeCreateCommand({ ...index, [key]: value }), /整数/)
  for (const name of ['', 'system.users', 'a$b', 'a\0b', 'a\nb'])
    assert.throws(() => nativeCreateCommand({ ...collection, name }))
  for (const options of ['[]', '{', 'null', '{"create":"else"}', '{"$db":"else"}', '{"0":"drop"}',
    '{"viewOn":"t"}', '{"writeConcern":{"w":0}}', '{"size":1e999}'])
    assert.throws(() => nativeCreateCommand({ ...collection, options }))
})

test('creation dialog previews without writing and keeps input for retry after a failed confirmation', async t => {
  const Dialog = await databaseComponent(t, 'NativeCreateDialog', {
    '../studio': 'export const useStudio = () => ({ tell() {} }), errorText = e => e.message',
    '../components/Modal.vue': 'export default (_, { slots }) => [slots.default(), slots.footer()]',
  })
  const sent = [], editor = [], created = []
  const ui = mountClient(t, () => {
    getCurrentInstance().appContext.components['el-button'] ??= (_, { slots, attrs }) => h('button', attrs, slots.default?.())
    return h(Dialog, { target: collection, connection: 'Mongo', disabled: false,
      onEditor: sql => editor.push(sql), onCreated: name => created.push(name),
      run: async op => { sent.push(op); if (sent.length === 1) throw Error('已存在同名集合') } })
  })
  const confirm = () => ui.all().find(el => el.props.type === 'primary')
  assert.equal(confirm().props.disabled, true)
  const field = ui.all().find(el => el.props['aria-label'] === '集合名称')
  field.value = 'events'
  field.props['onUpdate:modelValue'](field.value)
  await nextTick()
  const preview = ui.all().find(el => el.type === 'pre').text
  assert.deepEqual(JSON.parse(preview), { create: 'events', $db: 'archive' })
  ui.all().filter(el => el.type === 'button').at(-2).props.onClick()
  assert.deepEqual(editor, [preview])
  assert.equal(sent.length, 0)
  await confirm().props.onClick()
  await nextTick()
  assert.match(ui.role('alert')[0].text, /同名/)
  assert.deepEqual(created, [])
  field.value = 'events2'
  field.props['onUpdate:modelValue'](field.value)
  await nextTick()
  await confirm().props.onClick()
  assert.deepEqual(created, ['events2'])
  assert.equal(sent.length, 2)
})
