<script setup lang="ts">
import { computed } from 'vue'
import { BookOpenText, Boxes, ChevronRight, Database, Folder, FolderOpen, Layers3 } from 'lucide-vue-next'
import type { Request, Response } from './api'
import type { Branch } from './objectTree'
import type { Scope } from './metadata'
import ScopePicker from './ScopePicker.vue'

defineSlots<{ default(props: { node: Branch }): unknown }>()
const props = defineProps<{
  node: Branch
  current?: Scope
  collapsed: ReadonlySet<string>
  groups: ReadonlySet<string>
  request: (req: Request) => Promise<Response>
  revision: number
  disabled: boolean
}>()
const emit = defineEmits<{
  toggle: [node: Branch]
  activate: [scope: Scope]
  menu: [event: MouseEvent | KeyboardEvent]
  databases: [names: string[], parent: Scope]
  choose: [owner: Scope, index: number, name: string]
}>()
const labels: Record<string, string> = { DATABASE: '数据库', CATALOG: '目录', SCHEMA: '模式', CONTAINER: '容器', CLUSTER: '集群', BUCKET: 'Bucket' }
const icons: Record<string, typeof Database> = { DATABASE: Database, CATALOG: Layers3, SCHEMA: BookOpenText, CONTAINER: Boxes }
const label = computed(() => labels[props.node.kind] || props.node.kind)
const name = computed(() => props.node.name || '默认' + label.value)
const group = computed(() => props.node.kind === 'GROUP')
const open = computed(() => group.value ? props.groups.has(props.node.id) : !props.collapsed.has(props.node.id))
const placeholder = computed(() => props.node.picker && !props.node.name)
const activate = () => { if (props.node.owner && !placeholder.value) emit('activate', props.node.owner) }
</script>

<template>
  <div :class="node.kind && 'namespace-branch'" :data-kind="group ? undefined : node.kind || undefined">
    <div v-if="node.kind" class="namespace-row" :class="{ current: current && current === node.owner && !group }"
      @click.capture="activate" @focusin="activate">
      <span v-if="placeholder" class="placeholder truncate">未选择</span>
      <button v-else class="namespace-node" :aria-label="group ? name : label + ' ' + name" :aria-expanded="open" :title="name"
        @contextmenu.prevent="emit('menu', $event)" @keydown.shift.f10.prevent="emit('menu', $event)"
        @click="emit('toggle', node)" @keydown.left.prevent="open && emit('toggle', node)"
        @keydown.right.prevent="!open && emit('toggle', node)">
        <ChevronRight class="caret" :size="13" />
        <component :is="group ? (open ? FolderOpen : Folder) : icons[node.kind] || Layers3" :size="14" />
        <span class="truncate">{{ name }}</span><small v-if="!group && !node.picker">{{ node.kind }}</small>
      </button>
      <ScopePicker v-if="node.picker" multiple :model-value="node.picker.names" label="数据库"
        :action="node.picker.field === 'catalog' ? 'catalogs' : 'schemas'"
        :catalog="node.picker.field === 'schema' ? node.picker.parent.catalog : undefined"
        :schema="node.picker.field === 'catalog' ? node.picker.parent.schema || undefined : undefined"
        :request="request" :revision="revision" :disabled="disabled"
        @update:model-value="emit('databases', $event, node.picker.parent)" />
      <ScopePicker v-else-if="node.childPicker && node.owner" :model-value="node.name ? [node.name] : []"
        :action="node.childPicker.field === 'catalog' ? 'catalogs' : 'schemas'" :label="label"
        :catalog="node.childPicker.field === 'schema' ? node.owner.catalog : undefined" :request="request"
        :revision="revision" :disabled="disabled" @update:model-value="emit('choose', node.owner, node.childPicker.index, $event[0] || '')" />
    </div>
    <div v-if="open && !placeholder" :class="node.kind && 'namespace-children'" role="group" :aria-label="node.kind ? name : undefined">
      <slot :node="node" />
      <p v-if="group && !node.serverTools && !node.folders.length && !node.children.length" class="empty">当前驱动未提供此类对象</p>
      <NamespaceBranch v-for="child in node.children" :key="child.id" v-bind="props" :node="child"
        @toggle="emit('toggle', $event)" @activate="emit('activate', $event)" @menu="emit('menu', $event)"
        @databases="(names, parent) => emit('databases', names, parent)"
        @choose="(owner, index, value) => emit('choose', owner, index, value)">
        <template #default="slotProps"><slot v-bind="slotProps" /></template>
      </NamespaceBranch>
    </div>
  </div>
</template>

<style scoped>
.namespace-row.current { background: #f1f0fd; }
.placeholder, .empty { padding: 6px 5px; color: var(--muted); font-size: 11px; }
.placeholder { flex: 1; }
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
