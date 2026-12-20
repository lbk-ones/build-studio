import { test } from 'node:test'
import assert from 'node:assert/strict'
import { percent, segments, trends, uptime, utilization, warnings } from '../src/agentMonitor.ts'

test('区分采集缺失、空闲和使用率，容量未知时仍显示旧节点的基础信息', () => {
  assert.equal(utilization(undefined, 20), undefined)
  assert.equal(utilization(10, 15), undefined)
  assert.equal(utilization(0, 0), undefined)
  assert.equal(percent(utilization(120, 120)), '0.0%')
  assert.equal(percent(utilization(400, 0)), '100.0%')
  assert.equal(percent(undefined), '—')
  assert.equal(uptime(93000), '1 天 1 小时 50 分')
  assert.equal(uptime(undefined), '—')
})

test('按主机报告 CPU、内存、工作区及其他卷的高占用，离线不告警', () => {
  const health = { resources: { cpuUsage: 90, memoryTotal: 100, memoryAvailable: 4, diskTotal: 200, diskAvailable: 18 },
    host: { volumes: [{ mount: '/build', total: 500, available: 49 }, { mount: '/', total: 100, available: 11 }] } }
  assert.deepEqual(warnings({ health, connection: 'ONLINE' }), ['CPU', '内存', '工作区磁盘', '/build'])
  assert.deepEqual(warnings({ health, connection: 'OFFLINE' }), [])
  assert.deepEqual(warnings({ health: { resources: { cpuUsage: 4 } }, connection: 'ONLINE' }), [])
})

test('趋势不补零或跨越缺失心跳连线，真实的 0 速率保留', () => {
  const samples = [
    { at: 1000, network: { in: 0 } }, { at: 16000, network: { in: 200 } }, { at: 31000 },
    { at: 46000, network: { in: 330 } }, { at: 96000, network: { in: 70 } },
  ]
  assert.deepEqual(segments(samples, trends.network[0]).map(line => line.map(p => p.value)), [[0, 200], [330], [70]])
  assert.deepEqual(segments(samples, trends.disk[0]), [])
})
