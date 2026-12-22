<script setup lang="ts">
const props = defineProps<{
  horizontal?: boolean, percentage?: boolean, reverse?: boolean,
  modelValue: number, min: number, max: number, reset: number
}>()
const emit = defineEmits<{ 'update:modelValue': [value: number] }>()
let start = 0, initial = 0, scale = 1
function change(value: number) {
  emit('update:modelValue', Math.min(props.max, Math.max(props.min, Math.round(value))))
}
function drag(event: PointerEvent) {
  if (event.button !== 0) return
  const node = event.currentTarget as HTMLElement
  node.setPointerCapture(event.pointerId)
  start = props.horizontal ? event.clientY : event.clientX
  initial = props.modelValue
  const size = props.horizontal ? node.parentElement!.clientHeight : node.parentElement!.clientWidth
  scale = (props.horizontal || props.percentage ? 100 / Math.max(size, 1) : 1) * (props.reverse ? -1 : 1)
}
function move(event: PointerEvent) {
  if (!(event.currentTarget as HTMLElement).hasPointerCapture(event.pointerId)) return
  change(initial + ((props.horizontal ? event.clientY : event.clientX) - start) * scale)
}
</script>

<template>
  <div class="db-handle" role="separator" tabindex="0" :aria-orientation="horizontal ? 'horizontal' : 'vertical'"
    :aria-valuenow="modelValue" :aria-valuemin="min" :aria-valuemax="max"
    :aria-label="horizontal ? '调整 SQL 编辑器高度' : '调整对象浏览器宽度'" title="拖动调整大小，双击还原"
    @pointerdown.prevent="drag" @pointermove="move" @dblclick="change(reset)"
    @keydown.left.prevent="change(modelValue + (reverse ? 10 : -10))" @keydown.right.prevent="change(modelValue + (reverse ? -10 : 10))"
    @keydown.up.prevent="change(modelValue - 5)" @keydown.down.prevent="change(modelValue + 5)"
    @keydown.home.prevent="change(reset)" />
</template>

<style scoped>
.db-handle { position: relative; background: #e9ebf4; touch-action: none; user-select: none; z-index: 2; }
.db-handle[aria-orientation="vertical"] { cursor: col-resize; }
.db-handle[aria-orientation="horizontal"] { cursor: row-resize; }
.db-handle::after { content: ''; position: absolute; inset: -2px; }
.db-handle:hover, .db-handle:active { background: #b5abea; }
</style>
