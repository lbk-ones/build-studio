import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import test from 'node:test'
import { h, nextTick, ref } from 'vue'
import manifest from '../../internal/dbdrivers/templates.json' with { type: 'json' }
import { profileEngine, sqlEngine } from '../src/database/engineTemplate.ts'
import { databaseComponent, mountClient } from '../test-support/database-client.mjs'

test('each built-in database has a distinct packaged icon, shared by its drivers and compatibility modes', async t => {
  const Icon = await databaseComponent(t, 'DbEngineIcon')
  const engine = ref('')
  const { find } = mountClient(t, () => h(Icon, { engine: engine.value, size: 19 }))
  const seen = new Set()
  async function image(id) {
    engine.value = id
    await nextTick()
    const icon = find('db-engine-icon')
    assert.equal(icon.type, 'img', id)
    assert.equal(icon.props.width, 19)
    assert.equal(icon.props.height, 19)
    assert.equal(icon.props.alt, '')
    return icon.props.src
  }
  for (const { id, compatibility } of manifest.engines) {
    if (id === 'generic') continue
    const src = await image(id)
    assert.match(src, /^\/database-icons\/[a-z0-9]+\.(svg|png)$/)
    const file = await readFile(new URL('../public' + src, import.meta.url))
    assert.ok(file.length && !seen.has(src), id)
    seen.add(src)
    assert.equal(await image(profileEngine({ engine: 'generic', driverId: id + '@demo' })), src)
    for (const mode of Object.keys(compatibility ?? {})) assert.equal(await image(sqlEngine(id, mode)), src)
  }
  assert.equal(await image('postgres'), await image('postgresql'))
})

test('custom engines and missing images fall back without requesting a user-provided URL', async t => {
  const Icon = await databaseComponent(t, 'DbEngineIcon')
  const engine = ref('generic')
  const { all } = mountClient(t, () => h('div', [
    h(Icon, { engine: engine.value }),
    h(Icon, { engine: engine.value }, () => h('i')),
  ]))
  const visible = () => all().filter(el => ['i', 'img', 'svg'].includes(el.type))
  assert.deepEqual(visible().map(el => el.type), ['svg', 'i'])
  engine.value = 'https://unknown.invalid/logo'
  await nextTick()
  assert.deepEqual(visible().map(el => el.type), ['svg', 'i'])
  engine.value = 'mysql'
  await nextTick()
  for (const icon of visible()) icon.props.onError()
  await nextTick()
  assert.deepEqual(visible().map(el => el.type), ['svg', 'i'])
  engine.value = 'doris'
  await nextTick()
  assert.deepEqual(visible().map(el => el.type), ['img', 'img'])
})
