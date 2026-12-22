import { EditorSelection } from '@codemirror/state'
import type { EditorView, MouseSelectionStyle } from '@codemirror/view'
import type { EditorLanguage } from './dialect'
import { atCursor, splitSQL } from './sqlScript.ts'

// Leave double-click words, character drags and modifier gestures to CodeMirror.
// Parse once per triple click, not on each mousemove while extending a range.
export function sqlStatementSelection(view: EditorView, start: MouseEvent, language: EditorLanguage = 'sql'): MouseSelectionStyle | null {
  if (start.button !== 0 || start.detail !== 3 || start.altKey || start.shiftKey || start.ctrlKey || start.metaKey) return null
  const position = (event: MouseEvent) => {
    const hit = view.posAndSideAtCoords({ x: event.clientX, y: event.clientY }, false)
    // Both halves of a semicolon belong to the statement on its left.
    return hit.assoc < 0 && hit.pos > view.state.doc.lineAt(hit.pos).from ? hit.pos - 1 : hit.pos
  }
  let anchor = position(start)
  let doc = view.state.doc
  let text = doc.toString()
  let statements = splitSQL(text, language)
  function bounds(pos: number) {
    const line = doc.lineAt(pos)
    let statement = atCursor(statements, pos)
    if (!statement) return line
    let from = statement.from
    // Don't attach a trailing line comment to the next query, or fall back
    // to selecting several statements when clicking whitespace after one.
    if (text.startsWith('--', from) && /\s/.test(text[from + 2] ?? '') && /;\s*$/.test(text.slice(doc.lineAt(from).from, from))) {
      from = doc.lineAt(from).to
      while (from < statement.to && /\s/.test(text[from])) from++
    }
    if (line.to < from) {
      const previous = statements[statements.indexOf(statement) - 1]
      if (!previous || previous.to < line.from) return line
      statement = previous
      from = previous.from
    }
    const { to, end } = statement
    // Preserve a normal semicolon for copy/paste. SQL Server GO, Oracle / and
    // custom delimiters belong to the script, not to the selected statement.
    const last = text[end - 1] === ';' && /^\s*;$/.test(text.slice(to, end)) ? end : to
    if (line.from > last) return line
    return { from, to: last }
  }
  return {
    get(event) {
      const first = bounds(anchor)
      const last = event === start ? first : bounds(position(event))
      return last.from < first.from ? EditorSelection.single(first.to, last.from) : EditorSelection.single(first.from, last.to)
    },
    update(update) {
      if (!update.docChanged) return
      anchor = update.changes.mapPos(anchor)
      doc = update.state.doc
      text = doc.toString()
      statements = splitSQL(text, language)
    },
  }
}
