export const releasesPage = 'https://github.com/lbk-ones/build-studio/releases'

export function releaseTag(version: string) {
  const value = version.trim()
  if (!/^v?(?:0|[1-9]\d*)\.(?:0|[1-9]\d*)\.(?:0|[1-9]\d*)$/.test(value)) return ''
  return value.startsWith('v') ? value : 'v' + value
}

export function agentDownloadURL(version: string, platform: string, arch: string) {
  if (!['windows', 'linux', 'darwin'].includes(platform) || !['amd64', 'arm64'].includes(arch)) return ''
  const tag = releaseTag(version)
  if (!tag && version !== 'latest') return ''
  const filename = `buildstudio-agent-${platform}-${arch}.${platform === 'windows' ? 'exe' : 'tar.gz'}`
  return tag ? `${releasesPage}/download/${tag}/${filename}` : `${releasesPage}/latest/download/${filename}`
}
