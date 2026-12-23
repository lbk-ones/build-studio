import { clearSnippet, closeCompletion } from '@codemirror/autocomplete'
import { history, historyKeymap, insertBlankLine, isolateHistory, redo, undo } from '@codemirror/commands'
import { StateField, Transaction, type EditorState } from '@codemirror/state'
import { EditorView, keymap, type KeyBinding } from '@codemirror/view'

// A confirmed clear is a single undo step, even when initiated in the peer.
export function clearScript(target: EditorView) {
  if (target.state.readOnly || !target.state.doc.length) return false
  closeCompletion(target)
  clearSnippet(target)
  target.dispatch({
    changes: { from: 0, to: target.state.doc.length },
    selection: { anchor: 0 }, scrollIntoView: true, userEvent: 'delete.clear',
    annotations: isolateHistory.of('full'),
  })
  return true
}

// Use the pane receiving the key, including when its completion list is open.
export const lineBelow: KeyBinding = {
  key: 'Shift-Enter',
  run(view) {
    closeCompletion(view)
    return insertBlankLine(view)
  },
}

// Adjacent keystrokes from distinct panes should undo as separate operations.
const lastEditInPeer = StateField.define({
  create: () => false,
  update: (previous, tr) => tr.docChanged ? !!tr.annotation(Transaction.remote) : previous,
})
export const primaryHistory = [lastEditInPeer, history({
  joinToEvent: (tr, adjacent) => adjacent && tr.startState.field(lastEditInPeer) === !!tr.annotation(Transaction.remote),
})]

// Replay changes without moving the other editor's caret, copying its
// completion state or scrolling it to the insertion point.
export function mirrorEdits(state: EditorState, changes: readonly Transaction[]) {
  const updates: Transaction[] = []
  for (const tr of changes) {
    if (!tr.docChanged) continue
    const isolation = tr.annotation(isolateHistory)
    const update = state.update({
      changes: tr.changes,
      annotations: [Transaction.remote.of(true), Transaction.addToHistory.of(tr.annotation(Transaction.addToHistory) !== false),
        ...(isolation ? [isolateHistory.of(isolation)] : [])],
    })
    updates.push(update)
    state = update.state
  }
  return updates
}

// The primary editor owns one undo stack, including edits from before the
// split. Both native menu commands and keyboard shortcuts use that stack.
export function sharedHistory(primary: () => EditorView) {
  return [
    keymap.of(historyKeymap.map(binding => ({
      ...binding, run: () => binding.run?.(primary()) ?? false,
    }))),
    EditorView.domEventHandlers({
      beforeinput(event) {
        const command = event.inputType === 'historyUndo' ? undo : event.inputType === 'historyRedo' ? redo : undefined
        if (!command) return false
        event.preventDefault()
        return command(primary())
      },
    }),
  ]
}
