<script setup lang="ts">
defineOptions({ inheritAttrs: false })
const value = defineModel<string>({ default: '' })
</script>

<template>
  <div class="reference-input" data-reference-input>
    <el-input v-model="value" v-bind="$attrs" />
    <span class="reference-mark" title="支持参数和变量引用" aria-label="支持参数和变量引用">{ }</span>
  </div>
</template>

<style scoped>
.reference-input { display: flex; align-items: flex-start; gap: 5px; width: 100%; min-width: 0; }
.reference-mark { flex: none; font-family: monospace; color: var(--accent); }
</style>
