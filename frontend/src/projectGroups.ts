import { computed, type Ref } from 'vue'
import type { Overview } from './studio'

export function useProjectGroups(
  overview: Readonly<Ref<Overview | undefined>>,
  grouped: Ref<boolean>,
  selection: Ref<string>,
  counts: Readonly<Ref<Record<string, number | undefined>>>,
  otherName: string,
) {
  const registered = computed(() => overview.value?.projects ?? [])
  const ids = computed(() => new Set(registered.value.map(project => project.id)))
  const groupId = (projectId: string) => ids.value.has(projectId) ? projectId : 'other'

  const projects = computed(() => {
    const items = registered.value.map(({ id, name }) => ({ id, name, count: counts.value[id] ?? 0 }))
    let otherCount = 0
    for (const [id, count] of Object.entries(counts.value)) {
      if (groupId(id) === 'other') otherCount += count ?? 0
    }
    if (otherCount > 0) items.push({ id: 'other', name: otherName, count: otherCount })
    if (items.length > 1) {
      items.unshift({ id: '', name: '全部', count: items.reduce((sum, item) => sum + item.count, 0) })
    }
    return items
  })
  // 独立流水线和已移除项目也占一个分组，即使只登记了一个项目也要能切换。
  const showProjects = computed(() => grouped.value && projects.value.length > 1)
  const selected = computed(() => showProjects.value
    ? projects.value.find(project => project.id === selection.value)?.id ?? ''
    : '')
  return { projects, selected, showProjects, groupId }
}
