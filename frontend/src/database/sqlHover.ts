import { syntaxTree } from '@codemirror/language'
import { EditorView } from '@codemirror/view'
import { onBeforeUnmount, onMounted, shallowRef } from 'vue'
import { identifierInfo, type Hints, type IdentifierInfo } from './sqlCompletion'

type Pointer = { view: EditorView, x: number, y: number }

// Both halves of the final character must hit the same identifier. A click
// in the empty space after a line must not activate its last word.
export function sqlCharacterAt(point: Pointer) {
  const { view, x, y } = point
  const hit = view.posAndSideAtCoords(point)
  if (!hit) return
  const pos = hit.pos + (hit.assoc < 0 ? -1 : 0)
  if (pos < 0 || pos >= view.state.doc.length) return
  const rect = view.coordsForChar(pos)
  if (rect && x >= rect.left && x <= rect.right && y >= rect.top && y <= rect.bottom) return { pos, rect }
}

// The pointer can already be over a name when Ctrl/Command is pressed.
// Remember its coordinates, but do no parsing or lookups on plain mouse moves.
export function useSqlHover(engine: string, hints: Hints) {
  const tip = shallowRef<(IdentifierInfo & { left: number, top: number, above: boolean })>()
  let pointer: Pointer | undefined
  let timer: ReturnType<typeof setTimeout> | undefined
  let generation = 0
  function dismiss() {
    generation++
    clearTimeout(timer)
    tip.value = undefined
  }
  function clear() {
    pointer = undefined
    dismiss()
  }
  function schedule(point: Pointer) {
    const { view, x } = point
    const hit = sqlCharacterAt(point)
    if (!hit) return dismiss()
    const { pos, rect } = hit
    if (tip.value && tip.value.from <= pos && pos < tip.value.to) return
    dismiss()
    const ticket = generation
    timer = setTimeout(async () => {
      const { state } = view
      const node = syntaxTree(state).resolveInner(pos, 1)
      if (/^(String|LineComment|BlockComment|Bits|Bytes)$/.test(node.name)) return
      // For a large script, parse just the statement under the pointer.
      let scope = state.doc.length > 131072 ? node : null
      while (scope && scope.name !== 'Statement') scope = scope.parent
      if (state.doc.length > 131072 && (!scope || scope.to - scope.from > 131072)) return
      const start = scope?.from ?? 0
      try {
        const match = await identifierInfo(engine, hints, state.sliceDoc(start, scope?.to), pos - start)
        if (!match || ticket !== generation || view.state.doc !== state.doc || !view.dom.getClientRects().length) return
        const above = rect.bottom > window.innerHeight - 170
        tip.value = { ...match, from: start + match.from, to: start + match.to,
          left: Math.max(8, Math.min(x - 16, window.innerWidth - 340)),
          top: above ? rect.top - 6 : rect.bottom + 6, above }
      } catch { /* Missing permissions or incomplete SQL should not interrupt editing. */ }
    }, 160)
  }
  function key(event: KeyboardEvent) {
    if (event.key !== 'Control' && event.key !== 'Meta') return
    if (event.type === 'keyup') dismiss()
    else if (pointer && !event.repeat) schedule(pointer)
  }
  const events = EditorView.domEventObservers({
    mousemove(event, view) {
      if (event.buttons || !hints.describe) return clear()
      if (pointer?.view !== view) dismiss()
      pointer = { view, x: event.clientX, y: event.clientY }
      if (event.ctrlKey || event.metaKey) schedule(pointer)
      else dismiss()
    },
    mouseleave: clear, mousedown: clear, scroll: clear,
  })
  onMounted(() => {
    window.addEventListener('keydown', key)
    window.addEventListener('keyup', key)
    window.addEventListener('blur', clear)
  })
  onBeforeUnmount(() => {
    clear()
    window.removeEventListener('keydown', key)
    window.removeEventListener('keyup', key)
    window.removeEventListener('blur', clear)
  })
  return { tip, events, clear }
}
