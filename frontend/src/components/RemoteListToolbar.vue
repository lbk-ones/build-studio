<script setup lang="ts">
import { RefreshCw, Search } from 'lucide-vue-next'

const query = defineModel<string>('query', { required: true })
const filtered = defineModel<boolean>('filtered', { required: true })
defineProps<{
  label: string
  filterLabel: string
  count: number
  filterCount: number
  placeholder: string
  loading?: boolean
  disabled?: boolean
}>()
defineEmits<{ refresh: [] }>()
</script>

<template>
  <div class="remote-toolbar">
    <div class="filters" role="group" :aria-label="label + '筛选'">
      <button type="button" :aria-pressed="!filtered" :disabled="disabled" @click="filtered = false">{{ label }}<span>{{ count }}</span></button>
      <button type="button" :aria-pressed="filtered" :disabled="disabled" @click="filtered = true">{{ filterLabel }}<span>{{ filterCount }}</span></button>
    </div>
    <div class="search">
      <el-input v-model="query" clearable :prefix-icon="Search" :placeholder="placeholder" :aria-label="placeholder" :disabled="disabled" />
      <el-button class="icon-button" title="刷新" aria-label="刷新" :disabled="disabled" :loading="loading" @click="$emit('refresh')">
        <RefreshCw v-if="!loading" :size="15" />
      </el-button>
    </div>
  </div>
</template>

<style scoped lang="scss">
.remote-toolbar, .filters, .filters button, .search { display: flex; align-items: center; }
.remote-toolbar { gap: 12px; justify-content: space-between; flex-wrap: wrap; }
.filters { gap: 3px; border: 1px solid var(--line); background: white; padding: 3px; border-radius: 9px; }
.filters button {
  gap: 8px; border: 0; padding: 0 10px; border-radius: 6px; background: transparent; height: 27px;
  color: var(--muted); font-size: 12px; white-space: nowrap;
  span { font-size: 11px; font-variant-numeric: tabular-nums; }
  &:hover { color: var(--text); }
  &[aria-pressed=true] { color: var(--accent-dark); background: #efedff; font-weight: 650; }
}
.search { gap: 8px; }
.search .ep-input { width: 245px; }
</style>
