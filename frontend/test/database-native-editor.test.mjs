import assert from 'node:assert/strict'
import test from 'node:test'
import { CompletionContext, snippet } from '@codemirror/autocomplete'
import { redo, undo } from '@codemirror/commands'
import { syntaxTree } from '@codemirror/language'
import { EditorState } from '@codemirror/state'
import { getCurrentInstance, h, nextTick, ref } from 'vue'
import { databaseComponent, mountClient } from '../test-support/database-client.mjs'
import { objectKey } from '../src/database/dialect.ts'
import { nativeStatement, previewCommand } from '../src/database/nativeCommands.ts'
import { nativeCommandText, nativeCompletion, nativeLanguage } from '../src/database/nativeEditor.ts'
import { expandStar, metadataSource, parserFor } from '../src/database/sqlCompletion.ts'
import { clearScript, mirrorEdits, primaryHistory } from '../src/database/sqlSplit.ts'
import { templatesFor } from '../src/database/sqlTemplates.ts'

function editor(doc = '', extensions = []) {
  const view = { state: EditorState.create({ doc, extensions }) }
  view.dispatch = tr => { view.state = tr.state ?? view.state.update(tr).state }
  return view
}

test('native template menu and completion insert the same single executable command', () => {
  for (const [engine, version] of [['mongodb', '7'], ['redis', '7'], ['elasticsearch', '8'], ['influxdb', '1.8'], ['influxdb', '2.7']]) {
    const catalog = 'app-logs'
    const list = templatesFor(engine, version, catalog)
    assert.ok(list.length > 5)
    assert.equal(new Set(list.map(t => t.label)).size, list.length)
    const suggest = nativeCompletion(engine, () => ({ version, catalog }))
    const completions = suggest(new CompletionContext(editor().state, 0, true)).options
    for (const { label, text } of list) {
      const view = editor('', [nativeLanguage(engine)])
      snippet(text)(view, null, 0, 0)
      const command = view.state.doc.toString()
      assert.equal(nativeCommandText(view.state), command)
      assert.doesNotMatch(command, /\$\{/)
      assert.match(syntaxTree(view.state).toString(), /keyword|propertyName/)
      const typed = editor(label)
      const option = completions.find(o => o.label === label)
      option.apply(typed, option, 0, label.length)
      assert.equal(typed.state.doc.toString(), command)
      const stmt = nativeStatement(engine, command)
      assert.equal(stmt.sql, command)
      assert.equal(stmt.write, ['SET', 'insert', 'create', 'createIndex', 'write'].includes(label), command)
      if (engine === 'mongodb') assert.equal(Object.keys(JSON.parse(command))[0], label)
      if (engine === 'elasticsearch' && command.includes('\n')) JSON.parse(command.slice(command.indexOf('\n')))
      if (engine === 'influxdb' && !stmt.write) {
        if (version.startsWith('2')) assert.match(command, /^(?:buckets\(\)$|from\(bucket: "app-logs"\))/)
        else assert.match(command, /^(SELECT|SHOW)\b/)
      }
    }
  }
})

function complete(engine, text, data = {}) {
  const pos = text.indexOf('¦')
  const state = editor(text.replace('¦', ''), [nativeLanguage(engine)]).state
  const result = nativeCompletion(engine, () => data)(new CompletionContext(state, pos, true))
  assert.ok(result, text)
  const labels = result.options.map(item => item.label)
  const insert = label => {
    const option = result.options.find(o => o.label === label)
    assert.ok(option, text + ' => ' + label)
    const view = editor(state.doc.toString())
    if (typeof option.apply === 'function') option.apply(view, option, result.from, result.to ?? pos)
    else view.dispatch({ changes: { from: result.from, to: result.to ?? pos, insert: option.apply ?? option.label } })
    return view.state.doc.toString()
  }
  return { labels, insert }
}

test('index and collection creation templates offer context-specific options without replacing document creation', () => {
  const es = text => complete('elasticsearch', text)
  const mongo = (text, version = '7.0') => complete('mongodb', text, { version })
  const menu = es('¦')
  assert.match(menu.insert('create'), /^PUT \/books\/_create\/1\n/)
  const index = menu.insert('createIndex')
  assert.match(index, /^PUT \/books\n/)
  assert.deepEqual(JSON.parse(index.slice(index.indexOf('\n'))), {
    settings: { number_of_shards: 1, number_of_replicas: 0 }, mappings: { properties: { title: { type: 'text' } } },
  })
  assert.deepEqual(es('PUT /new-index\n{"¦"}').labels, ['settings', 'mappings', 'aliases'])
  assert.equal(es('PUT /new-index\n{"settings":{"nu¦":2}}').insert('number_of_shards'), 'PUT /new-index\n{"settings":{"number_of_shards":2}}')
  assert.ok(es('PUT /x\n{"settings":{}, "mappings":{"¦"}}').labels.includes('properties'))
  assert.ok(es('PUT /x/_mapping\n{"properties":{"date":{"¦"}}}').labels.includes('type'))
  assert.equal(es('PUT /x\n{"mappings":{"properties":{"title":{"type":"ke¦"}}}}').insert('keyword'), 'PUT /x\n{"mappings":{"properties":{"title":{"type":"keyword"}}}}')
  assert.ok(!es('PUT /x/_create/1\n{"¦"}').labels.includes('mappings'))
  assert.deepEqual(JSON.parse(mongo('¦').insert('create')), { create: 'books', capped: false })
  const options = mongo('{"create":"books", "¦"}').labels
  for (const field of ['capped', 'size', 'max', 'validator', 'collation', 'timeseries', '$db']) assert.ok(options.includes(field))
  assert.ok(!mongo('{"create":"books", "¦"}', '4.4').labels.includes('timeseries'))
  assert.ok(!mongo('{"find":"books", "¦"}').labels.includes('capped'))
  assert.equal(mongo('{"create":"books", "capped":f¦}').insert('false'), '{"create":"books", "capped":false}')
  assert.ok(mongo('{"create":"books", "validator":{"¦"}}').labels.includes('$jsonSchema'))
  assert.ok(mongo('{"create":"logs", "timeseries":{"¦"}}').labels.includes('timeField'))
  assert.equal(mongo('{"create":"books", "validationLevel":"s¦"}').insert('strict'), '{"create":"books", "validationLevel":"strict"}')
})

test('native hints follow database, object kind, syntax, and typed quotes', () => {
  const manual = editor('PING\nGET "key"')
  manual.dispatch({ selection: { anchor: 0, head: 4 } })
  assert.equal(nativeCommandText(manual.state), 'PING')
  const name = 'user "1"'
  const objects = [
    { type: 'KEY', name, catalog: '2' }, { type: 'KEY', name: 'user0', catalog: '0' },
    { type: 'COLLECTION', name: 'users', catalog: 'app' }, { type: 'MONGO VIEW', name: 'events', catalog: 'other' },
    { type: 'ES INDEX', name: 'logs+01', catalog: '' }, { type: 'ALIAS', name: 'latest', catalog: '' },
    { type: 'MEASUREMENT', name: 'cpu', catalog: 'host' }, { type: 'MEASUREMENT', name: 'cpu2', catalog: 'test' },
  ]
  const key = complete('redis', '@2 GET "us¦"', { objects, catalog: '0' })
  assert.deepEqual(key.labels, [name])
  assert.equal(key.insert(name), '@2 GET ' + JSON.stringify(name))
  assert.ok(complete('redis', 'SCAN 0 ¦').labels.includes('MATCH'))
  assert.ok(complete('redis', '@2 GE¦').labels.includes('GET'))
  assert.ok(!complete('redis', '¦').labels.includes('FLUSHDB'))
  const collection = complete('mongodb', '{"find": "us¦"}', { objects, catalog: 'app' })
  assert.deepEqual(collection.labels, ['users'])
  assert.deepEqual(JSON.parse(collection.insert('users')), { find: 'users' })
  assert.deepEqual(complete('mongodb', '{"find": "¦", "$db":"other"}', { objects, catalog: 'app' }).labels, ['events'])
  assert.equal(complete('mongodb', '{"fi¦": "a"}').insert('find'), '{"find": "a"}')
  assert.equal(complete('mongodb', '{"find":"a", "li¦"}').insert('limit'), '{"find":"a", "limit": }')
  assert.ok(complete('mongodb', '{"aggregate":"a","pipeline":[{"$¦"}]}').labels.includes('$match'))
  assert.equal(complete('elasticsearch', 'GET /lo¦', { objects }).insert('/logs+01'), 'GET /logs%2B01/')
  assert.ok(complete('elasticsearch', 'GET /¦', { objects }).labels.includes('/latest'))
  assert.ok(complete('elasticsearch', 'POST /books/_¦').labels.includes('/books/_search'))
  assert.equal(complete('elasticsearch', 'POST /_search\n{"qu¦"}').insert('query'), 'POST /_search\n{"query": }')
  const measurement = complete('influxdb', 'SELECT * FROM c¦', { objects, catalog: 'host', version: '1.8' })
  assert.deepEqual(measurement.labels, ['cpu'])
  assert.equal(measurement.insert('cpu'), 'SELECT * FROM cpu')
  assert.equal(complete('influxdb', 'SELECT * FROM "c¦"', { objects, catalog: 'host' }).insert('cpu'), 'SELECT * FROM "cpu"')
  const flux = 'from(bucket: "host") |> range(start: -1h) |> '
  const steps = complete('influxdb', flux + 'fi¦', { version: '2.7' })
  assert.match(steps.insert('filter'), /filter\(fn: \(r\) => r\._measurement == "weather"\)$/)
  assert.ok(!steps.labels.includes('to'))
  assert.deepEqual(complete('influxdb', flux + 'filter(fn: (r) => r._measurement == "¦")', { objects, catalog: 'test', version: '2.7' }).labels, ['cpu'])
})

test('Influx server object previews accept only version-specific read commands', () => {
  for (const [version, name] of [['1.8', 'SHOW STATS'], ['1.8', 'SHOW DIAGNOSTICS'], ['2.7', 'buckets()']]) {
    const item = { name, type: 'INFLUX INFO' }
    assert.equal(previewCommand(item, version), name)
    assert.equal(nativeStatement('influxdb', name).write, false)
    assert.equal(previewCommand(item, version === '2.7' ? '1.8' : '2.7'), '')
  }
  assert.equal(previewCommand({ name: 'orgs()', type: 'INFLUX INFO' }, '2.7'), '')
  assert.equal(previewCommand({ type: 'MEASUREMENT', name: 'cpu', catalog: 'dev' }, '1.8'), 'SELECT * FROM dev..cpu ORDER BY time DESC LIMIT 100')
  assert.equal(previewCommand({ type: 'MEASUREMENT', name: 'a"b', catalog: 'dev-1' }, '1.8'), 'SELECT * FROM "dev-1".."a\\"b" ORDER BY time DESC LIMIT 100')
})

test('clear affects the full document and is independently undoable through either pane', () => {
  const primary = editor('SELECT 1', [primaryHistory])
  const peer = editor('SELECT 1')
  peer.dispatch = spec => {
    const tr = peer.state.update(spec)
    peer.state = tr.state
    for (const op of mirrorEdits(primary.state, [tr])) primary.dispatch(op)
  }
  peer.dispatch({ changes: { from: 8, insert: '2' }, selection: { anchor: 1, head: 4 }, userEvent: 'input.type' })
  assert.ok(clearScript(peer))
  assert.equal(peer.state.doc.length, 0)
  assert.equal(primary.state.doc.length, 0)
  assert.equal(clearScript(peer), false)
  assert.ok(undo(primary))
  assert.equal(primary.state.doc.toString(), 'SELECT 12')
  assert.ok(redo(primary))
  assert.equal(primary.state.doc.length, 0)
  assert.equal(clearScript(editor('protected', [EditorState.readOnly.of(true)])), false)
})

test('toolbar keeps individual accessible icons and exposes clear for native commands', async t => {
  const Toolbar = await databaseComponent(t, 'SqlCleanupButtons', { '../studio': 'export const useStudio = () => ({})' })
  const native = ref(false)
  const calls = []
  const ui = mountClient(t, () => h(Toolbar, { native: native.value, disabled: false,
    clean: action => !!calls.push(action), onClear: () => calls.push('clear') }))
  const buttons = () => ui.all().filter(node => node.type === 'button')
  assert.equal(buttons().length, 4)
  for (const button of buttons()) {
    assert.ok(button.props['aria-label'] && button.props.title)
    assert.ok(button.children.some(child => child.type === 'svg'))
    button.props.onClick()
  }
  assert.deepEqual(calls, ['escape', 'identifiers', 'comments', 'clear'])
  native.value = true
  await nextTick()
  assert.deepEqual(buttons().map(node => node.props['aria-label']), ['清空编辑器'])
})

test('script library clear requires confirmation and leaves persisted content untouched', async t => {
  const Library = await databaseComponent(t, 'ScriptLibrary', {
    '../studio': 'export const useStudio = () => ({}), errorText = String, copyText = () => {}',
    '../components/Modal.vue': 'export default (_, {slots}) => [slots.default(), slots.footer()]',
    './DbEngineIcon.vue': 'export default () => null',
    './api': `
      const item = { id: 'one', name: 'read', scope: 'app', sql: 'GET "a"' }
      export const db = { scripts: async () => [item], readScript: async () => item }
    `,
    './SqlEditor.vue': `
      import { h } from 'vue'
      export default {
        props: ['doc'], emits: ['change'],
        setup(props, {expose, emit}) {
          expose({ clear: () => emit('change', '') })
          return () => h('pre', props.doc.sql)
        },
      }
    `,
  })
  const ui = mountClient(t, () => {
    const components = getCurrentInstance().appContext.components
    components['el-button'] ??= (_, {slots, attrs}) => h('button', attrs, slots.default?.())
    components['el-input'] ??= () => null
    return h(Library, { profile: { id: 'local', name: 'local', engine: 'redis' } })
  })
  await new Promise(resolve => setImmediate(resolve))
  const clear = () => ui.all().find(el => el.props['aria-label'] === '清空编辑器')
  const contents = () => ui.all().find(el => el.type === 'pre').text
  const click = async button => { button.props.onClick(); await nextTick() }
  await click(clear())
  assert.match(ui.role('alert')[0].text, /确定清空/)
  assert.equal(contents(), 'GET "a"')
  await click(ui.find('actions').children.find(el => el.type === 'button'))
  assert.equal(contents(), 'GET "a"')
  await click(clear())
  await click(ui.find('actions').children.find(el => el.props.type === 'danger'))
  assert.equal(contents(), '')
  assert.ok(clear().props.disabled)
  await click(ui.find('list').children[0])
  await click(ui.find('actions').children.find(el => el.props.type === 'danger'))
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(contents(), 'GET "a"')
})

test('completion and wildcard expansion quote special names and keep explicit quotes', async () => {
  const table = { name: 'book-stock', catalog: 'app', schema: '', type: 'TABLE' }
  const tables = [table]
  const hints = { tables: () => tables, describe: async () => new Map([[objectKey(table), [
    { name: 'id', type: 'INT' }, { name: 'order', type: 'TEXT' }, { name: 'a"b', type: 'TEXT' },
  ]]]) }
  const source = metadataSource('postgresql', hints)
  const suggest = sql => source(new CompletionContext(editor(sql.replace('¦', ''), [parserFor('postgresql').extension]).state, sql.indexOf('¦'), true))
  assert.equal((await suggest('SELECT * FROM bo¦')).options.find(o => o.label === 'book-stock').apply, '"book-stock"')
  assert.deepEqual((await suggest('SELECT b.¦ FROM "book-stock" b')).options.map(o => o.apply), ['id', '"order"', '"a""b"'])
  assert.equal((await suggest('SELECT b."i¦" FROM "book-stock" b')).options[0].apply, '"id"')
  const condition = await suggest('SELECT * FROM "book-stock" WHERE "i¦"')
  assert.equal(condition.options[0].apply, '"id"')
  assert.equal(condition.to - condition.from, 3)
  assert.equal((await suggest('SELECT "a¦" FROM "book-stock"')).options.find(o => o.type === 'property' && o.label.includes('b')).apply, '"a""b"')
  assert.equal((await expandStar('postgresql', hints, 'SELECT * FROM "book-stock"', 7)).insert, 'id, "order", "a""b"')
})
