import assert from 'node:assert/strict'
import test from 'node:test'
import { agentConfigJSON } from '../src/agentSetup.ts'

test('一键部署的 Shell 设置实时反映在配置预览，切换到手动部署不改变原模板', () => {
  const template = {
    agentId: 'test', password: 'test', listen: '', tlsCertFile: '', tlsKeyFile: '',
    shell: { enabled: false, allowlistEnabled: false, allowlist: {} },
  }
  const address = 'https://builder:18765'
  const preview = (directory, enabled) => JSON.parse(agentConfigJSON(template, address, directory, enabled))
  assert.deepEqual(preview().shell, { enabled: true, allowlistEnabled: false, allowlist: {} })
  assert.equal(preview().tlsCertFile, 'server.crt')
  assert.equal(preview(undefined, false).shell.enabled, false)
  assert.equal(preview(undefined, true).shell.enabled, true)
  const manual = preview('/etc/buildstudio/tls', true)
  assert.equal(manual.tlsCertFile, '/etc/buildstudio/tls/server.crt')
  assert.deepEqual(manual.shell, { enabled: false, allowlistEnabled: false, allowlist: {} })
  assert.equal(template.shell.enabled, false)
})
