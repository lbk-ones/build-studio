<script setup lang="ts">
defineProps<{ title: string; busy?: boolean; wide?: boolean; width?: string }>()
const emit = defineEmits<{ close: [] }>()
</script>

<template>
  <el-dialog class="studio-dialog" :model-value="true" :title="title" align-center append-to-body
    :width="width ?? (wide ? 'min(685px, calc(100vw - 40px))' : 'min(500px, calc(100vw - 40px))')"
    :show-close="!busy" :close-on-click-modal="!busy" :close-on-press-escape="!busy"
    @update:model-value="value => { if (!value) emit('close') }">
    <slot />
    <template v-if="$slots.footer" #footer><slot name="footer" /></template>
  </el-dialog>
</template>
