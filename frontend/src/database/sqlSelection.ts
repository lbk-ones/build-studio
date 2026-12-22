import { EditorSelection } from '@codemirror/state'
import type { EditorView, MouseSelectionStyle } from '@codemirror/view'

// Leave word selection, character drags and modifier gestures to CodeMirror.
// Its default triple click also selects the line break, joining two lines
// when typing over the selection. Use the document line's exact bounds.
export function sqlLineSelection(view: EditorView, start: MouseEvent): MouseSelectionStyle | null {
  if (start.button !== 0 || start.detail !== 3 || start.altKey || start.shiftKey || start.ctrlKey || start.metaKey) return null
  const position = (event: MouseEvent) => view.posAtCoords({ x: event.clientX, y: event.clientY }, false)
  let anchor = position(start)
  return {
    get(event) {
      const doc = view.state.doc
      const first = doc.lineAt(anchor)
      const last = event === start ? first : doc.lineAt(position(event))
      // An explicit drag after the third click still extends by whole lines.
      return last.from < first.from ? EditorSelection.single(first.to, last.from) : EditorSelection.single(first.from, last.to)
    },
    update(update) {
      if (update.docChanged) anchor = update.changes.mapPos(anchor)
    },
  }
}
