import { ref } from 'vue'
import { Window } from '@wailsio/runtime'

// The application title bar and full-screen database header control the same
// native window. Drag-to-restore can also change it outside either toolbar.
export const maximised = ref(false)
let revision = 0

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
