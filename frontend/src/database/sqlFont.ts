import { ref } from 'vue'

const key = 'build-studio.sql.font-size'
const minimum = 10, maximum = 28

// All mounted SQL views, including the other half of a split, use this size.
export const sqlFontSize = ref(13)
try {
  const saved = Number(localStorage.getItem(key))
  if (Number.isInteger(saved) && saved >= minimum && saved <= maximum) sqlFontSize.value = saved
} catch { /* Persistent browser storage is optional. */ }

export function zoomSqlFont(event: WheelEvent) {
  if ((!event.ctrlKey && !event.metaKey) || !event.deltaY) return
  event.preventDefault()
  event.stopPropagation()
  const size = Math.min(maximum, Math.max(minimum, sqlFontSize.value - Math.sign(event.deltaY)))
  if (size === sqlFontSize.value) return
  sqlFontSize.value = size
  try { localStorage.setItem(key, String(size)) } catch { /* Keep the in-memory preference. */ }
}
