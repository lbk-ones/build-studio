import assert from 'node:assert/strict'
import { test } from 'node:test'
import { remoteDirectory, remotePathText } from '../src/remotePath.ts'

test('Windows 主机路径可从地址栏切换盘符，复制后可直接使用', () => {
  const current = '/C:/work/terminal'
  assert.equal(remoteDirectory('D:\\项目\\data', current, true), '/D:/项目/data')
  assert.equal(remoteDirectory('e:/build', current, true), '/E:/build')
  assert.equal(remoteDirectory('D:', current, true), '/D:')
  assert.equal(remoteDirectory('..\\logs', current, true), '/C:/work/terminal/../logs')
  assert.equal(remoteDirectory('~\\docs', current, true), 'docs')
  assert.equal(remoteDirectory('/', current, true), '/')
  assert.equal(remotePathText('/', true), '/')
  assert.equal(remotePathText('/D:', true), 'D:\\')
  assert.equal(remotePathText('/D:/项目/data', true), 'D:\\项目\\data')
  assert.throws(() => remoteDirectory('\\\\host\\share', current, true), /UNC/)
})

test('Linux 与 SFTP 保留原有绝对路径与相对路径语义', () => {
  assert.equal(remoteDirectory('/var/log', '/home/terminal', false), '/var/log')
  assert.equal(remoteDirectory('..', '/home/terminal', false), '/home/terminal/..')
  assert.equal(remoteDirectory('etc', '/', false), '/etc')
  assert.equal(remoteDirectory('~', '/etc', false), '.')
  assert.equal(remoteDirectory('~/src', '/etc', false), 'src')
  assert.equal(remotePathText('/C:/files', false), '/C:/files')
})
