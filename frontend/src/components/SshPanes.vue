<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { GripVertical } from 'lucide-vue-next'
import { divider, minFiles, minTerminal, useSshSplit } from '../sshSplit'

const props = defineProps<{ split: boolean }>()
const panes = ref<HTMLElement>()
const { width, available, fits, terminalWidth, resize, reset, adjust } = useSshSplit()
const canSplit = computed(() => props.split && fits.value)
const columns = computed(() => canSplit.value ? terminalWidth.value + 'px ' + divider + 'px minmax(0, 1fr)' : undefined)
const dragging = ref(false)
let offset = 0
const observer = new ResizeObserver(([entry]) => {
  if (entry.contentRect.width > 0) width.value = Math.floor(entry.contentRect.width)
})
onMounted(() => { observer.observe(panes.value!) })
onBeforeUnmount(() => observer.disconnect())

function start(event: PointerEvent) {
  if (event.button !== 0 || !event.isPrimary) return
  const handle = event.currentTarget as HTMLElement
  offset = event.clientX - handle.getBoundingClientRect().left
  handle.setPointerCapture(event.pointerId)
  dragging.value = true
}

function move(event: PointerEvent) {
  if (!dragging.value || !event.isPrimary || !canSplit.value || !panes.value) return
  resize(event.clientX - panes.value.getBoundingClientRect().left - offset)
}

function keyboard(event: KeyboardEvent) {
  if (adjust(event.key, event.shiftKey)) event.preventDefault()
}

watch(canSplit, enabled => { if (!enabled) dragging.value = false })
</script>

<template>
  <div ref="panes" class="panes" :class="{ dragging, 'files-only': split && !canSplit }" :style="{ gridTemplateColumns: columns }">
    <slot />
    <div v-if="canSplit" role="separator" tabindex="0" aria-orientation="vertical" aria-label="调整终端和远程文件宽度"
      :aria-valuemin="minTerminal" :aria-valuemax="available - minFiles" :aria-valuenow="terminalWidth"
      :aria-valuetext="'终端 ' + terminalWidth + ' 像素，远程文件 ' + (available - terminalWidth) + ' 像素'"
      title="拖动或按左右方向键调整宽度，双击还原" class="divider"
      @pointerdown.prevent="start" @pointermove="move" @lostpointercapture="dragging = false"
      @dblclick="reset" @keydown="keyboard">
      <GripVertical :size="14" />
    </div>
    <slot name="files" />
  </div>
</template>

<style scoped lang="scss">
.panes {
  flex: 1; min-height: 0; min-width: 0; display: grid;
  grid-template-rows: minmax(0, 1fr); grid-template-columns: minmax(0, 1fr);
}
.files-only > :slotted(.terminal) { display: none; }
.divider {
  display: grid; place-items: center; position: relative; cursor: col-resize; touch-action: none; user-select: none;
  color: #8b91a9; outline: none;
  &::before { content: ""; position: absolute; width: 2px; top: 6px; bottom: 6px; border-radius: 3px; background: #dce0eb; }
  svg { z-index: 1; height: 32px; background: var(--canvas); pointer-events: none; }
}
.divider:hover, .divider:focus-visible, .dragging .divider {
  color: var(--accent);
  &::before { background: currentColor; width: 3px; }
}
.dragging { user-select: none; cursor: col-resize; }
</style>
