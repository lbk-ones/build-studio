<script lang="ts">
const vectors = new Set([
  'db2', 'doris', 'duckdb', 'elasticsearch', 'influxdb', 'mariadb', 'mongodb', 'opengauss',
  'redis', 'shenzhou', 'starrocks', 'trino', 'vastbase',
])
</script>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { Database } from 'lucide-vue-next'
import { engineTemplate } from './engineTemplate'

defineOptions({ inheritAttrs: false })
const props = withDefaults(defineProps<{ engine: string, size?: number }>(), { size: 16 })
// Resolve aliases and compatibility modes before building a local asset URL.
const src = computed(() => {
  const { id } = engineTemplate(props.engine || '')
  if (id === 'generic') return ''
  return import.meta.env.BASE_URL + 'database-icons/' + id + (vectors.has(id) ? '.svg' : '.png')
})
const failed = ref('')
</script>

<template>
  <img v-if="src && failed !== src" v-bind="$attrs" :key="src" class="db-engine-icon" :src="src" :width="size" :height="size"
    alt="" draggable="false" @error="failed = src" />
  <slot v-else><Database v-bind="$attrs" class="db-engine-icon" :size="size" aria-hidden="true" /></slot>
</template>

<style scoped>
.db-engine-icon { flex: none; object-fit: contain; vertical-align: middle; pointer-events: none; }
</style>
