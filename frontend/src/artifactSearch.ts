import type { ArtifactGroup } from './studio'

// 分组信息命中时保留本次执行全部文件，文件命中时只统计匹配项。接口按归档时间倒序返回。
export function filterArtifactGroups(groups: ArtifactGroup[], keyword: string): ArtifactGroup[] {
  const query = keyword.trim().toLowerCase()
  if (!query) return groups
  const matches = (value?: string) => value?.toLowerCase().includes(query)
  const byNumber = /^#\d+$/.test(query)
  return groups.flatMap(group => {
    if (byNumber) return group.number === Number(query.slice(1)) ? [group] : []
    if ([group.projectName, group.pipeline, group.agentName || '本机', group.tag?.name, group.tag?.code].some(matches)) {
      return [group]
    }
    const items = (group.items ?? []).filter(item =>
      [item.name, item.relativePath, item.sha256, item.commit].some(matches))
    if (!items.length) return []
    return [{ ...group, items, size: items.reduce((sum, item) => sum + item.size, 0), createdAt: items[0].createdAt }]
  })
}
