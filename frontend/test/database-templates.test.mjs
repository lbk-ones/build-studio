import test from 'node:test'
import assert from 'node:assert/strict'
import manifest from '../../internal/dbdrivers/templates.json' with { type: 'json' }
import { connectionTemplate, engineTemplate, sqlEngine, dialect } from '../src/database/engineTemplate.ts'
import { connectionEngineName, connectionMatches, driverOptions, engineMatches } from '../src/database/connection.ts'
import { qualified } from '../src/database/dialect.ts'
import { objectFolders } from '../src/database/objectFolders.ts'
import { formatJdbc, parseJdbc } from '../src/database/jdbc.ts'
import { templatesFor } from '../src/database/sqlTemplates.ts'

const custom = { engine: 'generic', id: 'generic@demo.1', urlPrefix: 'jdbc:demo://', port: 1234, kind: 'custom', installed: true }
const known = manifest.engines.filter(e => e.protocol !== 'builtin').flatMap(e => e.drivers.flatMap(f => f.versions.map(version => ({
  id: e.id + '@' + version, engine: e.id, version, urlPrefix: f.prefix, kind: f.kind, port: f.port,
}))))
const catalog = [...known, custom]

test('every shared template has valid editor, driver, snippet and folder references', () => {
  for (const e of manifest.engines) {
    for (const key of [e.id, ...Object.keys(e.compatibility ?? {}).map(mode => sqlEngine(e.id, mode))]) {
      const preset = engineTemplate(key)
      assert.ok(Object.hasOwn(manifest.dialects, preset.dialect), key)
      assert.ok(Object.hasOwn(manifest.folders, preset.folders), key)
      assert.ok(Object.hasOwn(manifest.scopes, preset.scope), key)
      const kinds = ['TABLE', 'VIEW', ...manifest.folders[preset.folders]]
      const groups = objectFolders(key, { kinds, namespaces: manifest.scopes[preset.scope], globals: preset.globals })
      assert.deepEqual(groups.map(g => g.kind), kinds, key)
      assert.ok(groups.every(g => g.label && !(g.global && g.relation)), key)
      assert.ok(objectFolders(key).every(f => f.label), key)
      if (preset.protocol === 'builtin') assert.deepEqual(templatesFor(key), [], key)
      else assert.ok(templatesFor(key).length > 5, key)
    }
  }
  for (const d of known) {
    const engine = sqlEngine({ engine: 'generic', driverId: d.id })
    assert.equal(engine, d.engine)
    const template = connectionTemplate(engine, d)
    assert.ok(Object.hasOwn(manifest.protocols, template.protocol))
    assert.equal(template.port, d.port)
    assert.equal(!!template.file, !d.port)
    const profile = { host: d.port ? 'db' : '', port: d.port, ssl: !!template.tls, database: d.port ? 'test' : ':memory:', options: undefined }
    assert.deepEqual(parseJdbc(formatJdbc(profile, d), catalog, d), { ...profile, driver: d }, d.id)
  }
})

test('DuckDB and Trino retain qualified catalogs, schemas and JDBC connection modes', () => {
  for (const [url, expected] of [
    ['jdbc:duckdb:', ':memory:'],
    ['jdbc:duckdb:orders.duckdb', 'orders.duckdb'],
    ['jdbc:trino://localhost:8443/tpch/tiny?SSL=true', 'tpch/tiny'],
    ['jdbc:trino://localhost:8080?SSL=false', ''],
  ]) {
    const address = parseJdbc(url, catalog)
    assert.equal(address.database, expected)
    assert.equal(formatJdbc(address, address.driver), url)
    assert.equal(qualified(address.driver.engine, { catalog: 'tpch', schema: 'tiny', name: 'orders' }), '"tpch"."tiny"."orders"')
  }
  for (const url of ['jdbc:duckdb:http://host/file', 'jdbc:trino://host/a/b/c', 'jdbc:trino://host/../b',
    'jdbc:trino://host/a?SSL=true&SSLVerification=NONE']) assert.throws(() => parseJdbc(url, catalog))
})

test('generic chooser recognizes registered protocols and keeps a fixed selection on refresh', () => {
  assert.equal(engineMatches('generic', '通用'), true)
  const picker = driverOptions(catalog, 'generic')
  assert.equal(picker.driver, custom)
  assert.equal(picker.drivers.length, catalog.length)
  assert.equal(driverOptions(known, 'generic', custom.id).driver, undefined)
  const fields = parseJdbc('jdbc:demo://host/store', catalog)
  assert.equal(fields.driver, custom)
  assert.equal(formatJdbc(fields, fields.driver), 'jdbc:demo://host:1234/store')
  assert.equal(connectionTemplate('generic', custom).tls, undefined)
  assert.deepEqual(objectFolders('generic').map(x => x.kind), ['TABLE','VIEW','FUNCTION','PROCEDURE'])
  assert.equal(qualified('generic', { catalog: 'db', schema: 'Data', name: 'Book"s' }), '"Data"."Book""s"')
  for (const address of ['jdbc:demo://db/x?password=foo', 'jdbc:demo://db/x?ssl=true', 'jdbc:demo://db/a/b', 'jdbc:demo://db/x;INIT=anything', 'jdbc:other://db/x'])
    assert.throws(() => parseJdbc(address, catalog))
})

test('generic connections preserve protocol-specific options, quoting, compatibility and search', () => {
  const sqlserver = parseJdbc('jdbc:sqlserver://localhost:1433;database=demo_schema;encrypt=false', catalog, custom)
  const profile = { engine: 'generic', driverId: sqlserver.driver.id }
  assert.equal(sqlserver.database, 'demo_schema')
  assert.equal(dialect(sqlEngine(profile)).language, 'transactsql')
  assert.equal(qualified(sqlEngine(profile), { catalog: 'a', schema: 'dbo', name: 'event' }), '[a].[dbo].[event]')
  assert.equal(connectionMatches(profile, 'mssql'), true)
  assert.match(connectionEngineName(profile), /SQL Server/)
  assert.equal(sqlEngine({ ...profile, driverId: 'gaussdb@custom' }, 'B'), 'gaussdb-b')
  assert.equal(sqlEngine({ ...profile, driverId: 'generic@sample' }, 'B'), 'generic')
  const badJava = { ...custom, agentJava: 17, requiredJava: 21 }
  const result = driverOptions([...known, badJava], 'generic', custom.id)
  assert.equal(result.incompatible, true)
  assert.equal(result.alternative, undefined, 'incompatible custom drivers cannot switch to an unrelated vendor')
})
