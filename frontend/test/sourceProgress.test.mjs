import assert from 'node:assert/strict'
import test from 'node:test'
import { sourceProgress } from '../src/sourceProgress.ts'

test('upload progress distinguishes packing, transfer, extraction and build', () => {
  const view = sourceProgress({ phase: 'uploading', sourceTotal: 1000, sourceBytes: 333, status: 'PREPARING' })
  assert.equal(view.percent, 33)
  assert.equal(view.label, '上传源码')
  assert.deepEqual(view.stages.map(s => s.state), ['done', 'done', 'current', 'pending', 'pending', 'pending', 'pending'])
  const failed = sourceProgress({ phase: 'extracting', sourceTotal: 100, sourceBytes: 100, status: 'FAILED' })
  assert.equal(failed.stages.at(-1).state, 'pending')
  assert.equal(failed.stages.at(-2).state, 'current')
})

test('direct Git checkout has no source transfer', () => {
  const view = sourceProgress({ phase: 'building', status: 'SUCCEEDED', sourceCommit: '123abc' })
  assert.deepEqual(view.stages.map(s => s.label), ['拉取 Git', 'Agent 构建'])
  assert.ok(view.stages.every(s => s.state === 'done'))
})
