<script setup lang="ts">
import { useStudio } from '../studio'
const store = useStudio()
</script>

<template>
  <span class="client-signature"><span>© 2026 Build Studio</span>
    <span v-if="store.info?.version" aria-label="客户端版本">v{{ store.info.version }}</span>
  </span>
</template>

<style scoped>
.client-signature { display: inline-flex; align-items: center; gap: 7px; font-size: 11px; line-height: 1.35; color: var(--muted); white-space: nowrap; }
.client-signature span + span { font-variant-numeric: tabular-nums; }
</style>
