<script setup lang="ts">
import { computed } from 'vue'
import { Maximize2, Minimize2 } from 'lucide-vue-next'

const props = defineProps<{ expanded: boolean }>()
defineEmits<{ toggle: [] }>()
const label = computed(() => props.expanded ? '还原终端' : '窗口内放大终端')
</script>

<template>
  <button type="button" :title="label + ' (Ctrl+Shift+Enter)'" :aria-label="label"
    :aria-pressed="expanded" aria-keyshortcuts="Control+Shift+Enter" @click="$emit('toggle')">
    <Minimize2 v-if="expanded" :size="16" />
    <Maximize2 v-else :size="16" />
  </button>
</template>
