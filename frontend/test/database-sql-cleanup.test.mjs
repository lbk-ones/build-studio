import { test } from 'node:test'
import assert from 'node:assert/strict'
import { EditorState, EditorSelection } from '@codemirror/state'
import { undo, redo } from '@codemirror/commands'
import { cleanupSQL } from '../src/database/sqlCleanup.ts'
import { mirrorEdits, primaryHistory } from '../src/database/sqlSplit.ts'

function unquote(doc, language = 'sql') {
  return cleanupSQL(EditorState.create({ doc }), language, 'identifiers')?.newDoc.toString() ?? doc
}

test('removes only the delimiters of plain quoted names, including pasted qualified paths', () => {
  for (const [language, source, expected] of [
    ['transactsql', 'SELECT [u].[用户编号] AS [编号] FROM [shop].[dbo].[Users] [u]', 'SELECT u.用户编号 AS 编号 FROM shop.dbo.Users u'],
    ['transactsql', 'SELECT[id]FROM[#temp]', 'SELECT id FROM #temp'],
    ['postgresql', 'SELECT "b"."book_id" FROM "public"."Books" AS "b"', 'SELECT b.book_id FROM public.Books AS b'],
    ['mysql', 'SELECT `表`.`字段1` FROM `目录`.`表`', 'SELECT 表.字段1 FROM 目录.表'],
    ['sql', 'SELECT [s].`id`, "s"."name" FROM [schema].[foo] AS "s"', 'SELECT s.id, s.name FROM schema.foo AS s'],
    ['sqlite', 'SELECT [books].`id` FROM "main"."books"', 'SELECT books.id FROM main.books'],
    ['dm', 'UPDATE "App"."UserData" SET "name" = :name', 'UPDATE App.UserData SET name = :name'],
  ]) {
    assert.equal(unquote(source, language), expected)
    assert.equal(unquote(expected, language), expected)
  }
})

test('leaves data, comments, procedural strings, quoted punctuation and incomplete names intact', () => {
  for (const [language, source] of [
    ['postgresql', String.raw`SELECT '"id" -- [title] \n \t', E'it\'s "quoted"', $body$ SELECT "id"; $body$, "a""b", "a.b", "2days", "first name"`],
    ['transactsql', "SELECT N'it''s [id]', [has]]bracket], [Gross sales] /* [inside] */ -- [note]"],
    ['mysql', "SELECT \"value\", 'a\\' `raw`', `a``b` FROM t WHERE col=\"abc\" # `id`"],
    ['hive', 'SELECT "value" FROM t WHERE name="abc"'],
    ['plsql', "SELECT q'[isn''t \"data\"]' FROM dual"],
    ['sql', 'SELECT "unfinished'],
    ['transactsql', 'SELECT [unfinished'],
    ['mysql', 'SELECT `unfinished'],
    ['postgresql', 'SELECT arr[idx], arr [idx], ARRAY[col], ARRAY [col], arr[1] FROM t'],
  ]) assert.equal(unquote(source, language), source, language)
})

test('multi-selection uses full document context, never removes half a pair and keeps selection orientation', () => {
  const doc = 'SELECT \'"text"\', "field", "other" FROM [books]'
  const range = value => EditorSelection.range(doc.indexOf(value) + value.length, doc.indexOf(value))
  const selection = EditorSelection.create([range('"text"'), range('"field"'), range('"other'), range('[books]')], 1)
  const state = EditorState.create({ doc, selection, extensions: EditorState.allowMultipleSelections.of(true) })
  const result = cleanupSQL(state, 'sql', 'identifiers').state
  assert.equal(result.doc.toString(), 'SELECT \'"text"\', field, "other" FROM books')
  assert.equal(result.selection.mainIndex, 1)
  assert.ok(result.selection.main.anchor > result.selection.main.head)
  assert.deepEqual(result.selection.ranges.map(r => result.sliceDoc(r.from, r.to)), ['"text"', 'field', '"other', 'books'])
})

test('no-op, read-only and empty scripts do not dispatch an edit', () => {
  for (const action of ['comments', 'identifiers']) {
    for (const doc of ['', "SELECT '-- [id]'"]) assert.equal(cleanupSQL(EditorState.create({ doc }), 'sql', action), undefined)
    const state = EditorState.create({ doc: 'SELECT "id" -- note', extensions: EditorState.readOnly.of(true) })
    assert.equal(cleanupSQL(state, 'sql', action), undefined)
  }
})

test('each cleanup is a separate undo step in a split script, even next to typing in the same pane', () => {
  let primary = EditorState.create({ extensions: primaryHistory })
  let peer = EditorState.create()
  function edit(tr) {
    peer = tr.state
    primary = mirrorEdits(primary, [tr])[0].state
    assert.ok(peer.doc.eq(primary.doc))
  }
  const doc = 'SELECT "title" FROM "books" -- note'
  edit(peer.update({ changes: { from: 0, insert: doc }, selection: EditorSelection.cursor(10), userEvent: 'input.type' }))
  edit(cleanupSQL(peer, 'postgresql', 'identifiers'))
  assert.equal(peer.selection.main.head, 9)
  edit(cleanupSQL(peer, 'postgresql', 'comments'))
  assert.equal(peer.doc.toString(), 'SELECT title FROM books')
  edit(peer.update({ changes: { from: peer.doc.length, insert: ';' }, userEvent: 'input.type' }))
  const view = { get state() { return primary }, dispatch(tr) {
    primary = tr.state
    peer = mirrorEdits(peer, [tr])[0].state
    assert.ok(peer.doc.eq(primary.doc))
  } }
  for (const expected of ['SELECT title FROM books', 'SELECT title FROM books -- note', doc, '']) {
    assert.ok(undo(view))
    assert.equal(primary.doc.toString(), expected)
  }
  assert.ok(redo(view))
  assert.equal(peer.doc.toString(), doc)
})
