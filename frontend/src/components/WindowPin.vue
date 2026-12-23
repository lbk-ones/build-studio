<script setup lang="ts">
import { computed } from 'vue'
import { Pin, PinOff } from 'lucide-vue-next'
import { pinned, pinPending, togglePin } from '../windowControls'
import { errorText, useStudio } from '../studio'

const store = useStudio()
const label = computed(() => pinned.value ? '取消置顶' : '窗口置顶')
async function toggle() {
  try { await togglePin() }
  catch (error) { store.tell('无法切换窗口置顶状态，' + errorText(error)) }
}
</script>

<template>
  <button class="window-pin" type="button" :title="label" :aria-label="label" :aria-pressed="pinned"
    :disabled="pinPending" @click="toggle">
    <PinOff v-if="pinned" :size="15" /><Pin v-else :size="15" />
  </button>
</template>

<style scoped>
.window-pin {
  display: grid; place-items: center; --wails-draggable: no-drag;
  width: 46px; height: 100%; padding: 0; border: 0; color: #4c5267; background: transparent;
}
.window-pin:hover { background: #edf0f7; }
.window-pin[aria-pressed=true] { color: var(--accent-dark); background: #ebe9fb; }
</style>
