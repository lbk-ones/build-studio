import test from 'node:test'
import assert from 'node:assert/strict'
import { driverOptions, requiredJava } from '../src/database/connection.ts'

const current = { id: 'hive@4.2.1', engine: 'hive', kind: 'native', requiredJava: 21, installed: false }
const previous = { id: 'hive@4.1.0', engine: 'hive', kind: 'native', requiredJava: 17, installed: true }
const local = { id: 'local-hive', engine: 'hive', kind: 'custom', installed: true }
function catalog(agentJava) {
  return [{ engine: 'mysql', id: 'mysql@8', requiredJava: 17 }, local, current, previous]
    .map(d => ({ ...d, agentJava }))
}

test('a new connection picks a built-in driver in catalog order supported by the actual JDBC runtime', () => {
  for (const [java, id] of [[17, previous.id], [20, previous.id], [21, current.id], [25, current.id]]) {
    const result = driverOptions(catalog(java), 'hive')
    assert.equal(result.java, java)
    assert.equal(result.driver.id, id)
    assert.equal(result.incompatible, false)
    assert.equal(result.alternative, undefined)
    assert.deepEqual(result.drivers.map(d => d.id), [local.id, current.id, previous.id])
  }
})

test('a saved or manually selected version is retained after refresh, even if unavailable or deprecated', () => {
  const old = driverOptions(catalog(21), 'hive', previous.id)
  assert.equal(old.driver.id, previous.id)
  const mismatch = driverOptions(catalog(17), 'hive', current.id)
  assert.equal(mismatch.driver.id, current.id)
  assert.equal(mismatch.incompatible, true)
  assert.equal(mismatch.alternative.id, previous.id)
  const removed = driverOptions([previous], 'hive', current.id)
  assert.equal(removed.driver, undefined)
  assert.equal(removed.incompatible, false)
  assert.equal(driverOptions(catalog(21), 'hive', local.id).driver.id, local.id)
})

test('offline and legacy catalogs do not report a Java mismatch when the Agent runtime is unknown', () => {
  for (const unknown of [undefined, 0, -1, NaN, '17']) {
    const options = driverOptions(catalog(unknown), 'hive')
    assert.equal(options.java, undefined)
    assert.equal(options.driver.id, current.id)
    assert.equal(options.incompatible, false)
  }
  assert.equal(requiredJava({ ...current, requiredJava: undefined }), 21)
  assert.equal(requiredJava({ ...current, requiredJava: 23 }), 23)
  assert.equal(requiredJava({ ...local, requiredJava: 0 }), 17)
  assert.equal(driverOptions([], 'hive').driver, undefined)
})

test('custom-only and insufficient runtimes keep the download selection without a false recommendation', () => {
  const options = driverOptions([{ ...local, agentJava: 17 }], 'hive')
  assert.equal(options.driver.id, local.id)
  assert.equal(options.incompatible, false)
  const legacy = driverOptions(catalog(11), 'hive')
  assert.equal(legacy.driver.id, current.id)
  assert.equal(legacy.incompatible, true)
  assert.equal(legacy.alternative, undefined)
  const custom = driverOptions([{ ...current, agentJava: 17 }, local], 'hive', current.id)
  assert.equal(custom.alternative.id, local.id)
})

test('native clients work without Java and never appear in the generic JDBC picker', () => {
  const clients = ['redis', 'mongodb', 'influxdb', 'elasticsearch'].map(engine => ({
    engine, id: engine + '@builtin', kind: 'builtin', installed: true,
  }))
  for (const java of [undefined, 11, 21]) {
    const drivers = [...catalog(java), ...clients]
    const jdbc = driverOptions(drivers, 'generic')
    assert.deepEqual(jdbc.drivers, catalog(java))
    for (const client of clients) {
      const { driver, incompatible } = driverOptions(drivers, client.engine)
      assert.equal(driver, client)
      assert.equal(incompatible, false)
      assert.equal(driverOptions(drivers, 'generic', client.id).driver, undefined)
      assert.equal(driverOptions(catalog(java), client.engine, client.id).driver, undefined)
    }
  }
})
