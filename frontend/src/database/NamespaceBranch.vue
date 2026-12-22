<script setup lang="ts">
import { computed } from 'vue'
import { BookOpenText, Boxes, ChevronRight, Database, Layers3 } from 'lucide-vue-next'
import type { Request, Response } from './api'
import type { Namespace } from './metadata'
import ScopePicker from './ScopePicker.vue'

const props = defineProps<{
  nodes: (Namespace & { id: string, index: number, name: string })[]
  depth: number
  collapsed: ReadonlySet<string>
  catalog: string
  request: (req: Request) => Promise<Response>
  revision: number
  disabled: boolean
}>()
const emit = defineEmits<{ toggle: [id: string], choose: [index: number, name: string] }>()
const node = computed(() => props.nodes[props.depth])
const labels: Record<string, string> = { DATABASE: '数据库', CATALOG: '目录', SCHEMA: '模式', CONTAINER: '容器' }
const icons: Record<string, typeof Database> = { DATABASE: Database, CATALOG: Layers3, SCHEMA: BookOpenText, CONTAINER: Boxes }
const label = computed(() => labels[node.value.kind] || node.value.kind)
const name = computed(() => node.value.name || '默认' + label.value)
const open = computed(() => !props.collapsed.has(node.value.id))
</script>

<template>
  <slot v-if="!node" />
  <div v-else class="namespace-branch" :data-kind="node.kind">
    <div class="namespace-row">
      <button class="namespace-node" :aria-label="label + ' ' + name" :aria-expanded="open" :title="name"
        @click="emit('toggle', node.id)" @keydown.left.prevent="open && emit('toggle', node.id)"
        @keydown.right.prevent="!open && emit('toggle', node.id)">
        <ChevronRight class="caret" :size="13" /><component :is="icons[node.kind] || Layers3" :size="14" />
        <span class="truncate">{{ name }}</span><small>{{ node.kind }}</small>
      </button>
      <ScopePicker v-if="node.selectable && node.field" :model-value="node.name ? [node.name] : []"
        :action="node.field === 'catalog' ? 'catalogs' : 'schemas'"
        :label="label" :catalog="node.field === 'schema' ? catalog : undefined" :request="request"
        :revision="revision" :disabled="disabled" @update:model-value="emit('choose', node.index, $event[0] || '')" />
    </div>
    <div v-if="open" class="namespace-children" role="group" :aria-label="name">
      <NamespaceBranch v-bind="props" :depth="depth + 1" :key="node.id" @toggle="emit('toggle', $event)"
        @choose="(index, value) => emit('choose', index, value)"><slot /></NamespaceBranch>
    </div>
  </div>
</template>

<style scoped>
.namespace-row, .namespace-node { display: flex; align-items: center; }
.namespace-row { border-radius: 5px; }
.namespace-row:hover { background: #eff1f9; }
.namespace-node { flex: 1; min-width: 0; height: 29px; gap: 6px; padding: 0 4px 0 5px; color: #393f59;
  border: 0; background: transparent; cursor: pointer; text-align: left; }
.namespace-node svg { flex: none; color: #5073a2; }
.namespace-node .caret { color: #7c86a2; }
.namespace-node[aria-expanded=true] .caret { transform: rotate(90deg); }
.namespace-node small { color: var(--muted); font-size: 10px; letter-spacing: .03em; }
.namespace-children { margin-left: 11px; padding-left: 2px; border-left: 1px solid #e2e6f0; }
</style>
