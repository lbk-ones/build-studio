import { computed, type Ref } from 'vue'
import { useStudio } from './studio'

export function useProjectGroups(
  grouped: Ref<boolean>,
  selection: Ref<string>,
  counts: Readonly<Ref<Record<string, number | undefined>>>,
  otherName: string,
) {
  const store = useStudio()
  const registered = computed(() => store.overview?.projects ?? [])
  const ids = computed(() => new Set(registered.value.map(project => project.id)))
  const groupId = (projectId: string) => ids.value.has(projectId) ? projectId : 'other'

  const projects = computed(() => {
    const items = registered.value.map(({ id, name }) => ({ id, name, count: counts.value[id] ?? 0 }))
    let otherCount = 0
    for (const [id, count] of Object.entries(counts.value)) {
      if (groupId(id) === 'other') otherCount += count ?? 0
    }
    if (otherCount > 0) items.push({ id: 'other', name: otherName, count: otherCount })
    return items
  })
  const selected = computed(() => {
    if (!grouped.value) return ''
    if (registered.value.length === 1) return registered.value[0]?.id ?? ''
    return projects.value.find(project => project.id === selection.value)?.id ?? projects.value[0]?.id ?? ''
  })
  const showProjects = computed(() => grouped.value && registered.value.length > 1)
  return { projects, selected, showProjects, groupId }
}
