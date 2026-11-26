<script setup lang="ts">
import { statuses } from '../studio'
defineProps<{ status: string }>()
</script>

<template>
  <el-tag class="run-status" size="small" round :data-status="status"><i></i>{{ statuses[status] ?? status }}</el-tag>
</template>
