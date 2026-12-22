import { isolateHistory } from '@codemirror/commands'
import type { EditorState } from '@codemirror/state'
import type { EditorLanguage } from './dialect'
import { sqlIdentifierQuoteEdits, sqlLineCommentEdits } from './sqlScript.ts'

export type SQLCleanup = 'identifiers' | 'comments'

export function cleanupSQL(state: EditorState, language: EditorLanguage, action: SQLCleanup) {
  if (state.readOnly || !state.doc.length) return
  const selections = state.selection.ranges.filter(range => !range.empty)
  const edits = action === 'identifiers' ? sqlIdentifierQuoteEdits : sqlLineCommentEdits
  const changes = edits(state.doc.toString(), language, selections.length ? selections : undefined)
  if (changes.length) return state.update({
    changes, annotations: isolateHistory.of('full'), userEvent: 'input.sqlCleanup', scrollIntoView: true,
  })
}
