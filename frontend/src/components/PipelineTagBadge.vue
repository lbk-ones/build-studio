<script setup lang="ts">
import type { PipelineTag } from '../studio'

defineProps<{ tag?: PipelineTag | null }>()

const colors = { dev: 'primary', qa: 'success', pre: 'warning', prd: 'danger' } as const
</script>

<template>
  <el-tag class="pipeline-tag-badge" size="small" effect="light"
    :type="colors[tag?.id as keyof typeof colors] ?? 'info'" :title="tag ? `${tag.name} (${tag.code})` : '未标记'">
    {{ tag ? `${tag.name} (${tag.code})` : '未标记' }}
  </el-tag>
</template>

<style scoped>
.pipeline-tag-badge { max-width: 100%; min-width: 0; font-weight: 650; vertical-align: middle; }
.pipeline-tag-badge :deep(.ep-tag__content) { overflow: hidden; text-overflow: ellipsis; }
</style>
