import { computed, type Ref } from 'vue'
import type { PipelineTag } from './studio'

export function useTagGroups<T>(
  items: Readonly<Ref<T[]>>,
  tags: Readonly<Ref<PipelineTag[]>>,
  grouped: Readonly<Ref<boolean>>,
  selection: Readonly<Ref<string>>,
  tagId: (item: T) => string,
) {
  const groups = computed(() => {
    const counts = new Map<string, number>()
    for (const item of items.value) {
      const id = tagId(item)
      counts.set(id, (counts.get(id) ?? 0) + 1)
    }
    return tags.value.flatMap(tag => {
      const count = counts.get(tag.id)
      return count ? [{ id: tag.id, name: `${tag.name} (${tag.code})`, count }] : []
    })
  })
  const selected = computed(() => grouped.value
    ? (groups.value.find(group => group.id === selection.value) ?? groups.value[0])?.id ?? ''
    : '')
  const showGroups = computed(() => grouped.value && groups.value.length > 1)
  return { groups, selected, showGroups }
}
