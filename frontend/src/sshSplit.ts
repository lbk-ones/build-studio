import { computed, ref } from 'vue'

export const divider = 14
export const minTerminal = 360
export const minFiles = 325
const defaultRatio = 0.63

// Keep the chosen proportion per session. A temporarily narrow viewport
// should clamp the rendered width without overwriting that preference.
export function useSshSplit() {
  const ratio = ref(defaultRatio)
  const width = ref(0)
  const available = computed(() => width.value - divider)
  const fits = computed(() => available.value >= minTerminal + minFiles)
  const limit = (value: number) => Math.max(minTerminal, Math.min(Math.round(value), available.value - minFiles))
  const terminalWidth = computed(() => limit(available.value * ratio.value))

  function resize(value: number) {
    if (fits.value) ratio.value = limit(value) / available.value
  }

  function reset() {
    ratio.value = defaultRatio
  }

  function adjust(key: string, large: boolean) {
    const delta = large ? 80 : 20
    switch (key) {
      case 'ArrowLeft': resize(terminalWidth.value - delta); break
      case 'ArrowRight': resize(terminalWidth.value + delta); break
      case 'Home': resize(minTerminal); break
      case 'End': resize(available.value - minFiles); break
      case 'Enter': reset(); break
      default: return false
    }
    return true
  }

  return { width, available, fits, terminalWidth, resize, reset, adjust }
}
