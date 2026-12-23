import { ref } from 'vue'
import { Window } from '@wailsio/runtime'

// The application title bar and full-screen database header control the same
// native window. Drag-to-restore can also change it outside either toolbar.
export const maximised = ref(false)
export const pinned = ref(false)
export const pinPending = ref(false)
let revision = 0

// Both title bars drive a single native window, including while the
// previous title bar is disappearing during a full-screen transition.
export async function togglePin() {
  if (pinPending.value) return
  pinPending.value = true
  try {
    const next = !pinned.value
    await Window.SetAlwaysOnTop(next)
    pinned.value = next
  } finally {
    pinPending.value = false
  }
}

export async function windowState() {
  const request = ++revision
  try {
    const current = await Window.IsMaximised()
    if (request === revision) maximised.value = current
  } catch {
    // Native controls are unavailable in browser-only previews.
  }
}

export async function toggleMaximise() {
  await Window.ToggleMaximise()
  await windowState()
}
