import assert from 'node:assert/strict'
import { test } from 'node:test'
import { effectScope, nextTick, ref } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import { divider, minFiles, minTerminal, useSshSplit } from '../src/sshSplit.ts'
import { registerTerminalTabs, useTerminalNavigation, useTerminalWorkspace } from '../src/terminalWorkspace.ts'
import { batchInput, canSendCommands, shellUnavailable, showNativeSessions, usesNativeTerminal } from '../src/agentShell.ts'

test('批量发送只接受可写的原生终端，保留缩进和空行，每行回车且不重复补回车', () => {
  const live = { id: 'terminal', agentID: 'linux', kind: 'agent', sendInput: async () => {} }
  assert.deepEqual([
    live, { ...live, kind: 'ssh' }, { ...live, kind: 'files' }, { ...live, kind: 'command' },
    { ...live, status: '已断开', sendInput: undefined }, { ...live, agentID: undefined },
  ].filter(canSendCommands), [live])
  assert.deepEqual(batchInput('hostname'), { input: 'hostname\r', lines: 1 })
  assert.deepEqual(batchInput('echo 前\r\n  echo 后\n\nhostname\r'), {
    input: 'echo 前\r  echo 后\r\rhostname\r', lines: 4,
  })
  for (const input of ['', ' \n', 'echo \t', 'hello\x1b[A', 'a'.repeat(65536)]) {
    assert.ok(batchInput(input).error)
    assert.equal(batchInput(input).input, undefined)
  }
})

test('普通模式重新进入 Agent Shell 选回原标签，保留显式指定的节点和主动返回的列表', async () => {
  setActivePinia(createPinia())
  const router = createRouter({
    history: createMemoryHistory(),
    routes: ['/agents', '/agent-shell', '/ssh-shell'].map(path => ({ path, component: {} })),
  })
  const workspace = useTerminalWorkspace()
  const { resumeAgent } = useTerminalNavigation(router)
  const scope = effectScope()
  const selections = []
  scope.run(() => registerTerminalTabs(() => [
    ...['first', 'second'].map(id => ({
      id, agentID: 'builder', kind: 'agent', select: () => selections.push(id),
    })),
    { id: 'files', agentID: 'other', kind: 'files', select: () => selections.push('files') },
    { id: 'ssh', kind: 'ssh', select: () => selections.push('ssh') },
  ]))
  assert.deepEqual(workspace.agentTabs.map(tab => tab.id), ['first', 'second', 'files'])
  await router.push('/agents')
  await resumeAgent('second')
  assert.equal(router.currentRoute.value.path, '/agents')
  await router.push('/agent-shell')
  for (const id of [undefined, 'closed', 'ssh']) await resumeAgent(id)
  assert.equal(router.currentRoute.value.fullPath, '/agent-shell')
  await resumeAgent('second')
  assert.equal(router.currentRoute.value.fullPath, '/agent-shell?agent=builder')
  await resumeAgent('files')
  assert.equal(router.currentRoute.value.fullPath, '/agent-shell?agent=builder')
  await router.push('/agent-shell')
  await resumeAgent('files')
  assert.equal(router.currentRoute.value.fullPath, '/agent-shell?agent=other')
  assert.deepEqual(selections, ['second', 'files'])
  scope.stop()
})

test('HTTPS 在线节点上报原生终端能力后可交互，白名单或待升级节点不能打开交互会话', () => {
  const node = {
    management: 'ENABLED', connection: 'ONLINE', address: 'https://builder:8080',
    capabilities: { shell: { enabled: true, allowlistEnabled: false, native: true } },
  }
  assert.equal(usesNativeTerminal(node), true)
  const offline = { ...node, connection: 'OFFLINE' }
  assert.equal(showNativeSessions(offline, true), true)
  assert.equal(showNativeSessions(offline, false), false)
  for (const change of [{ address: 'http://builder:8080' }, { management: 'DISABLED' }, { connection: 'OFFLINE' }]) {
    assert.equal(usesNativeTerminal({ ...node, ...change }), false)
  }
  for (const [shell, reason] of [
    [null, '请升级远程 Agent'],
    [{ enabled: false, allowlistEnabled: false }, 'Agent Shell 未开启'],
    [{ enabled: true, allowlistEnabled: false }, '请升级远程 Agent'],
    [{ enabled: true, allowlistEnabled: true }, '命令白名单为空'],
    [{ enabled: true, commands: ['uptime'] }, ''],
    [{ enabled: true, allowlistEnabled: true, native: true, commands: ['uptime'] }, ''],
  ]) {
    const other = { ...node, capabilities: { shell } }
    assert.equal(usesNativeTerminal(other), false)
    assert.equal(showNativeSessions(other, true), false)
    assert.equal(shellUnavailable(other), reason)
  }
})

test('各会话独立记住分屏比例，缩窄窗口再恢复时保留手动设置', () => {
  const first = useSshSplit()
  const second = useSshSplit()
  first.width.value = second.width.value = 1000 + divider
  first.resize(450)
  assert.equal(first.terminalWidth.value, 450)
  assert.equal(second.terminalWidth.value, 630)
  first.width.value = minFiles + minTerminal + divider
  assert.equal(first.fits.value, true)
  assert.equal(first.terminalWidth.value, minTerminal)
  first.width.value--
  assert.equal(first.fits.value, false)
  first.resize(0)
  first.width.value = 1200 + divider
  assert.equal(first.terminalWidth.value, 540)
  first.reset()
  assert.equal(first.terminalWidth.value, 756)
})

test('分隔线支持两侧限位、方向键、快速移动和复位', () => {
  const split = useSshSplit()
  split.width.value = 1000 + divider
  split.resize(-200)
  assert.equal(split.terminalWidth.value, minTerminal)
  split.adjust('ArrowRight', true)
  split.adjust('ArrowLeft', false)
  assert.equal(split.terminalWidth.value, minTerminal + 60)
  split.adjust('End', false)
  split.adjust('ArrowRight', false)
  assert.equal(split.terminalWidth.value, 1000 - minFiles)
  split.adjust('Home', false)
  assert.equal(split.terminalWidth.value, minTerminal)
  split.adjust('Enter', false)
  assert.equal(split.terminalWidth.value, 630)
  assert.equal(split.adjust('Tab', false), false)
})

test('放大时跨 SSH、白名单和原生终端切换，分别打开 SSH 选择页和新 Agent 会话', async () => {
  setActivePinia(createPinia())
  const router = createRouter({
    history: createMemoryHistory(),
    routes: ['/ssh-shell', '/agent-shell'].map(path => ({ path, component: {} })),
  })
  await router.push('/ssh-shell')
  const workspace = useTerminalWorkspace()
  workspace.expanded = true
  const { select, newTerminal, newSSH, cycle } = useTerminalNavigation(router)
  const ssh = effectScope()
  const agent = effectScope()
  const current = ref('ssh-1')
  let closed = 0
  let chooser = ''
  ssh.run(() => registerTerminalTabs(() => ['ssh-1', 'ssh-2'].map(id => ({
    id, name: '同名凭证', target: 'test', kind: 'ssh',
    active: router.currentRoute.value.path === '/ssh-shell' && current.value === id,
    select: () => { current.value = id },
    newSession: () => { current.value = ''; chooser = 'ssh' },
    close: () => { closed++ },
  }))))
  agent.run(() => registerTerminalTabs(() => ['command', 'interactive'].map(agentID => ({
    id: agentID, agentID, name: agentID, target: 'test', kind: agentID === 'command' ? 'command' : 'agent',
    active: router.currentRoute.value.query.agent === agentID,
    newSession: agentID === 'interactive' ? () => { chooser = 'interactive' } : undefined,
  }))))
  const choose = async id => {
    await select(workspace.tabs.find(tab => tab.id === id))
    await nextTick()
    assert.equal(workspace.current?.id, id)
  }
  await choose('ssh-2')
  await choose('command')
  await newTerminal()
  assert.equal(router.currentRoute.value.fullPath, '/agent-shell')
  await choose('interactive')
  await newTerminal()
  assert.equal(chooser, 'interactive')
  await newSSH()
  assert.equal(chooser, 'ssh')
  assert.equal(workspace.current, undefined)
  await choose('command')
  await choose('ssh-1')
  await cycle(-1)
  assert.equal(workspace.current?.id, 'interactive')
  await cycle(1)
  assert.equal(workspace.current?.id, 'ssh-1')
  assert.equal(workspace.expanded, true)
  assert.equal(closed, 0)
  assert.equal(workspace.tabs.length, 4)
  agent.stop()
  assert.equal(workspace.tabs.length, 2)
  ssh.stop()
  assert.equal(workspace.tabs.length, 0)
})
