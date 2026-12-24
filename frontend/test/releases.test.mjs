import assert from 'node:assert/strict'
import test from 'node:test'
import { agentDownloadURL, releaseTag } from '../src/releases.ts'

const releases = 'https://github.com/lbk-ones/build-studio/releases'

test('Agent downloads use official release assets for all six targets, even without a version list', () => {
  for (const os of ['windows', 'darwin', 'linux']) {
    for (const arch of ['amd64', 'arm64']) {
      const name = 'buildstudio-agent-' + os + '-' + arch + (os === 'windows' ? '.exe' : '.tar.gz')
      assert.equal(agentDownloadURL('latest', os, arch), releases + '/latest/download/' + name)
      for (const version of ['1.0.32', ' v1.0.32 '])
        assert.equal(agentDownloadURL(version, os, arch), releases + '/download/v1.0.32/' + name)
    }
  }
})

test('release links reject invalid tags, platforms and paths', () => {
  for (const version of ['', 'v1', 'v1.01.0', '1.0.3-rc1', '1.2.3/other', '../latest', 'https://example.com']) {
    assert.equal(releaseTag(version), '')
    assert.equal(agentDownloadURL(version, 'linux', 'arm64'), '')
  }
  assert.equal(agentDownloadURL('latest', 'linux', '../arm64'), '')
  assert.equal(agentDownloadURL('latest', 'other', 'amd64'), '')
})
