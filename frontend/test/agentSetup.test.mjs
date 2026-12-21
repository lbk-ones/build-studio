import assert from 'node:assert/strict'
import test from 'node:test'
import { agentConfigJSON, agentTags, databaseSetupIssue } from '../src/agentSetup.ts'

test('一键部署的 Shell 设置实时反映在配置预览，切换到手动部署不改变原模板', () => {
  const template = {
    agentId: 'test', password: 'test', listen: '', tlsCertFile: '', tlsKeyFile: '',
    controllerCertificates: { test: '-----BEGIN CERTIFICATE-----\npublic\n-----END CERTIFICATE-----\n' },
    shell: { enabled: false, allowlistEnabled: false, allowlist: {} },
  }
  const address = 'https://builder:18765'
  const preview = (directory, enabled) => JSON.parse(agentConfigJSON(template, address, directory, enabled))
  assert.deepEqual(preview().shell, { enabled: true, allowlistEnabled: false, allowlist: {} })
  assert.equal(preview().tlsCertFile, 'server.crt')
  assert.equal(preview(undefined, false).shell.enabled, false)
  assert.equal(preview(undefined, true).shell.enabled, true)
  const manual = preview('/etc/buildstudio/tls', true)
  assert.deepEqual(preview().controllerCertificates, template.controllerCertificates)
  assert.deepEqual(manual.controllerCertificates, template.controllerCertificates)
  assert.equal(manual.tlsCertFile, '/etc/buildstudio/tls/server.crt')
  assert.deepEqual(manual.shell, { enabled: false, allowlistEnabled: false, allowlist: {} })
  assert.equal(template.shell.enabled, false)
})

test('手工和 SSH 部署使用一致的数据库限制，关闭中转还原模板', () => {
  const template = {
    shell: { enabled: false, allowlistEnabled: false, allowlist: {} },
    database: { enabled: false, readOnly: false, fileAccess: false, allowedHosts: [], idleMinutes: 30, maxSessions: 6 },
  }
  const database = { enabled: true, fileAccess: true, readOnly: true, maxSessions: 3, idleMinutes: 7,
    allowedHosts: agentTags('db.internal:3306， [::1]:5432 db.internal:3306') }
  assert.equal(databaseSetupIssue(database), '')
  assert.deepEqual(database.allowedHosts, ['db.internal:3306', '[::1]:5432'])
  const preview = (dir, policy) => JSON.parse(agentConfigJSON(template, 'https://builder:18765', dir, false, policy))
  assert.deepEqual(preview(undefined, database).database, database)
  assert.deepEqual(preview('/etc/agent', database).database, database)
  assert.deepEqual(preview(undefined, { ...database, enabled: false }).database, template.database)
  for (const entry of ['db:0', 'abc', '*:1234', 'db:99999', 'db:0001', '::1:8080', 'http://host:1234']) {
    assert.ok(databaseSetupIssue({ ...database, allowedHosts: [entry] }), entry)
  }
  assert.ok(databaseSetupIssue({ ...database, idleMinutes: 1441 }))
  assert.ok(databaseSetupIssue({ ...database, maxSessions: 0 }))
})
