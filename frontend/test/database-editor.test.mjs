import { after, test } from 'node:test'
import assert from 'node:assert/strict'
import { fileURLToPath } from 'node:url'
import { createServer } from 'vite'
import { EditorState, EditorSelection, Transaction } from '@codemirror/state'
import { autocompletion, completionStatus, startCompletion } from '@codemirror/autocomplete'
import { undo, redo } from '@codemirror/commands'
import { lineBelow, mirrorEdits, primaryHistory } from '../src/database/sqlSplit.ts'
import { sqlStatementSelection } from '../src/database/sqlSelection.ts'
import { sqlFontSize, zoomSqlFont } from '../src/database/sqlFont.ts'
import { objectKey } from '../src/database/dialect.ts'

const server = await createServer({
  root: fileURLToPath(new URL('../', import.meta.url)), configFile: false, logLevel: 'silent',
  server: { middlewareMode: true, hmr: false, watch: null }, optimizeDeps: { noDiscovery: true },
})
after(() => server.close())
const { identifierInfo, identifierJump, resolveTable } = await server.ssrLoadModule('/src/database/sqlCompletion.ts')
const { sqlCharacterAt } = await server.ssrLoadModule('/src/database/sqlHover.ts')

test('SQL selection leaves double-click words, single-click drags and modified gestures to CodeMirror', () => {
  const view = { posAndSideAtCoords: () => assert.fail('native gestures should not be intercepted') }
  const button = { button: 0, detail: 3 }
  for (const event of [{ detail: 1 }, { detail: 2 }, { button: 2 }, { shiftKey: true }, { altKey: true }, { ctrlKey: true }, { metaKey: true }])
    assert.equal(sqlStatementSelection(view, { ...button, ...event }), null)
})

function triple(doc, language, pos, assoc = 1) {
  const view = { state: EditorState.create({ doc }), posAndSideAtCoords: ({ x }) => ({ pos: x, assoc }) }
  const start = { button: 0, detail: 3, clientX: pos }
  const selection = sqlStatementSelection(view, start, language).get(start)
  return view.state.sliceDoc(selection.main.from, selection.main.to)
}

test('triple-click selects the complete multiline statement, keeping its semicolon and excluding adjacent SQL', () => {
  const query = "SELECT 用户_编号, 'a;b' AS title,\n  author_id  -- ignore ; here\nFROM books\nWHERE id IN (SELECT id FROM users);"
  const doc = 'SELECT 0; ' + query + ' SELECT 2;\n\n-- end'
  for (const word of ['用户_编号', 'a;b', 'author_id', 'ignore', 'FROM books', 'WHERE', 'users', ');']) {
    assert.equal(triple(doc, 'postgresql', doc.indexOf(word)), query)
  }
  assert.equal(triple(doc, 'postgresql', doc.indexOf('SELECT 2')), 'SELECT 2;')
  assert.equal(triple(doc, 'postgresql', doc.indexOf('\n\n') + 1), '')
  assert.equal(triple(doc, 'postgresql', doc.length), '-- end')
  assert.equal(triple('SELECT 1;\r\nSELECT\r\n  id FROM books\r\n', 'sql', 20), 'SELECT\n  id FROM books')
  assert.equal(triple('SELECT 1;SELECT 2;', 'sql', 9), 'SELECT 2;')
  assert.equal(triple('SELECT 1;SELECT 2;', 'sql', 9, -1), 'SELECT 1;')
  const trailing = 'SELECT 1;SELECT 2;   -- tail ;'
  assert.equal(triple(trailing, 'sql', trailing.length), 'SELECT 2;')
  assert.equal(triple(trailing + '\nSELECT 3;', 'sql', trailing.length), 'SELECT 2;')
  assert.equal(triple(trailing + '\nSELECT 3;', 'sql', trailing.length + 5), 'SELECT 3;')
})

test('triple-click respects dialect strings, batch separators, custom delimiters and compound statements', () => {
  for (const [language, before, statement, after, word] of [
    ['postgresql', '', 'SELECT $$a;b$$,\n  2;', '\nSELECT 3', '2'],
    ['mysql', 'DELIMITER //\n', 'CREATE PROCEDURE p()\nBEGIN\nSELECT 1;\nEND', '//\nDELIMITER ;\nSELECT 2;', 'SELECT 1'],
    ['tsql', 'SELECT 1\nGO\n', 'SELECT [a;b]\nFROM [dbo].[t]', '\nGO\nSELECT 2;', 'dbo'],
    ['sql', 'SELECT 1;\n', '/* query hint ; */\nSELECT a\nFROM t;', '\nSELECT 2;', 'FROM'],
  ]) {
    const sql = before + statement + after
    assert.equal(triple(sql, language, sql.indexOf(word)), statement)
  }
})

test('triple-click drag selects whole statements in either direction and maps the anchor through edits', () => {
  const query = 'SELECT\n  book_id\nFROM books;'
  const view = { state: EditorState.create({ doc: 'SELECT 0;\n' + query + '\nSELECT 2;' }), posAndSideAtCoords: ({ x }) => ({ pos: x, assoc: 1 }) }
  const style = sqlStatementSelection(view, { button: 0, detail: 3, clientX: 20 })
  const selectionAt = clientX => {
    const { from, to } = style.get({ clientX }).main
    return view.state.sliceDoc(from, to)
  }
  assert.equal(selectionAt(2), 'SELECT 0;\n' + query)
  assert.equal(selectionAt(29), query)
  assert.equal(selectionAt(view.state.doc.length), query + '\nSELECT 2;')
  const edit = view.state.update({ changes: { from: 0, insert: '-- preceding line\n' } })
  view.state = edit.state
  style.update(edit)
  assert.equal(selectionAt(view.state.doc.line(4).from), query)
})

test('SQL font zoom handles both modifier keys and leaves normal scrolling alone', () => {
  const before = sqlFontSize.value
  let prevented = 0, stopped = 0
  const wheel = (deltaY, keys) => zoomSqlFont({ deltaY, ...keys,
    preventDefault: () => prevented++, stopPropagation: () => stopped++ })
  wheel(-120)
  wheel(0, { metaKey: true })
  assert.equal(prevented, 0)
  assert.equal(sqlFontSize.value, before)
  wheel(-120, { ctrlKey: true })
  assert.equal(sqlFontSize.value, before + 1)
  wheel(120, { metaKey: true })
  assert.equal(sqlFontSize.value, before)
  for (let i = 0; i < 50; i++) wheel(-1, { metaKey: true })
  assert.equal(sqlFontSize.value, 28)
  for (let i = 0; i < 50; i++) wheel(1, { ctrlKey: true })
  assert.equal(sqlFontSize.value, 10)
  assert.equal(prevented, 102)
  assert.equal(stopped, prevented)
  sqlFontSize.value = before
})

test('Shift+Enter dismisses completion, preserving the active SQL line and moving below it', () => {
  assert.equal(lineBelow.key, 'Shift-Enter')
  for (const [text, selection, expected, cursor] of [
    ['SELECT 1;\nSELECT 2;', EditorSelection.single(3), 'SELECT 1;\n\nSELECT 2;', 10],
    ['  SELECT id', EditorSelection.single(3, 6), '  SELECT id\n  ', 14],
    ['', EditorSelection.single(0), '\n', 1],
  ]) {
    let state = EditorState.create({ doc: text, selection, extensions: [autocompletion({ override: [() => null] }), primaryHistory] })
    let other = EditorState.create({ doc: text })
    const view = {
      get state() { return state },
      dispatch(transaction) {
        const tr = transaction instanceof Transaction ? transaction : state.update(transaction)
        state = tr.state
        if (tr.docChanged) other = mirrorEdits(other, [tr])[0].state
      },
    }
    startCompletion(view)
    assert.equal(completionStatus(state), 'pending')
    assert.ok(lineBelow.run(view))
    assert.equal(completionStatus(state), null)
    assert.equal(state.doc.toString(), expected)
    assert.ok(other.doc.eq(state.doc))
    assert.equal(state.selection.main.head, cursor)
    assert.ok(undo(view))
    assert.equal(state.doc.toString(), text)
  }
})

const book = { catalog: 'library', schema: 'public', name: 'books', type: 'TABLE', comment: 'Books' }
const author = { ...book, name: 'authors', comment: 'Authors' }
const title = { name: 'title', type: 'VARCHAR', comment: 'Book title' }
const key = { name: 'id', type: 'INT', primaryKey: true }
const hints = {
  tables: () => [book, author], connection: () => book,
  describe: async () => new Map([[objectKey(book), [key, title]], [objectKey(author), [key]]]),
}

test('hover uses table and column metadata from the active statement and JOIN aliases', async () => {
  const sql = 'SELECT id FROM authors; SELECT b.id, title, id FROM public.books AS b JOIN authors a ON b.id=a.id'
  const hover = pos => identifierInfo('postgresql', hints, sql, pos)
  assert.equal((await hover(sql.indexOf('id'))).table, author)
  assert.equal((await hover(sql.indexOf('b.id'))).table, book)
  assert.equal((await hover(sql.indexOf('b.id') + 2)).column, key)
  assert.equal((await hover(sql.indexOf('title'))).column.comment, 'Book title')
  assert.equal(await hover(sql.indexOf('id FROM public')), undefined)
  assert.equal((await hover(sql.indexOf('books'))).clickable, true)
  assert.equal((await hover(sql.indexOf('b JOIN'))).table, book)
  assert.equal((await hover(sql.lastIndexOf('id'))).table, author)
})

test('hover preserves case and quoting and resolves exact names outside the object page', async () => {
  const table = { ...book, name: 'Book.List', schema: 'stats' }
  const field = { ...title, name: 'Gross sales' }
  const lookup = {
    tables: () => [book],
    lookup: async (path, exact) => {
      assert.equal(exact, true)
      assert.deepEqual(path, ['stats', 'Book.List'])
      return [table]
    },
    describe: async () => new Map([[objectKey(table), [field]]]),
  }
  const query = 'SELECT "B"."Gross sales" FROM stats."Book.List" "B"'
  const found = await identifierInfo('postgresql', lookup, query, query.indexOf('sales'))
  assert.equal(found.table, table)
  assert.equal(found.column, field)
  assert.equal(query.slice(found.from, found.to), '"Gross sales"')
  const mssql = 'SELECT b.[Gross sales] FROM [stats].[Book.List] b'
  assert.equal((await identifierInfo('sqlserver', lookup, mssql, mssql.indexOf('Gross'))).column, field)
})

test('hover does not confuse subqueries, UNION arms and surrounding expressions', async () => {
  const query = 'SELECT MAX(b.id) FROM books b WHERE EXISTS (SELECT b.id FROM authors b) UNION SELECT b.id FROM books b'
  const hover = pos => identifierInfo('postgresql', hints, query, pos)
  assert.equal((await hover(query.indexOf('id'))).table, book)
  assert.equal((await hover(query.indexOf('id FROM authors'))).table, author)
  assert.equal((await hover(query.lastIndexOf('id'))).table, book)
})

test('hovering strings, comments and function calls does not access the database', async () => {
  const query = "SELECT 'title', $$title$$, /* title */ title(x) FROM books -- title"
  for (const hit of query.matchAll(/title/g)) {
    assert.equal(await identifierInfo('postgresql', { tables: () => assert.fail('unexpected lookup') }, query, hit.index), undefined)
  }
})

test('Ctrl-click on the final half of a word hits the character, not the whitespace after it', () => {
  const view = {
    state: EditorState.create({ doc: 'books' }),
    posAndSideAtCoords: () => ({ pos: 5, assoc: -1 }),
    coordsForChar: () => ({ top: 10, bottom: 22, left: 32, right: 40 }),
  }
  assert.equal(sqlCharacterAt({ view, x: 39, y: 15 }).pos, 4)
  assert.equal(sqlCharacterAt({ view, x: 41, y: 15 }), undefined)
})

test('Ctrl-click opens a real table, an alias or a unique field before considering script matches', async () => {
  const sql = 'WITH books AS (SELECT 1 AS title) SELECT b.title, id FROM books b JOIN authors a ON b.id = a.id'
  const jump = pos => identifierJump('postgresql', hints, sql, pos)
  assert.equal((await jump(sql.lastIndexOf('books'))).table, book)
  assert.equal((await jump(sql.indexOf('b.title'))).table, book)
  const field = await jump(sql.lastIndexOf('title'))
  assert.equal(field.table, book)
  assert.equal(field.column, title)
  assert.equal((await jump(sql.lastIndexOf('id'))).table, author)
  // Ambiguous unqualified id must not pick the first table.
  const alternate = await jump(sql.indexOf('id FROM'))
  assert.deepEqual(alternate, { from: sql.indexOf('id ='), to: sql.indexOf('id =') + 2 })
  const ddl = 'DROP TABLE public.books'
  assert.equal((await identifierJump('postgresql', hints, ddl, ddl.lastIndexOf('books'))).table, book)
  const fragment = 'SELECT books.title'
  assert.equal((await identifierJump('postgresql', hints, fragment, fragment.indexOf('title'))).column, title)
})

test('Ctrl-click falls back to CTEs, aliases and exact editor tokens, including offline scripts', async () => {
  const offline = { tables: () => undefined }
  for (const [sql, word, name, language, context] of [
    ['WITH grouped AS (SELECT 1 AS k) SELECT grouped.k FROM grouped', 'grouped', 'grouped', 'postgresql',
      { tables: () => [], lookup: async () => { throw new Error('unavailable') } }],
    ['SELECT id AS amount FROM books WHERE amount > 0 ORDER BY amount', 'amount', 'amount', 'postgresql', hints],
    ['SELECT title FROM missing AS x WHERE x.title IS NOT NULL', 'x.', 'x', 'postgresql', offline],
    ['SELECT 1 AS "Net Sales"; SELECT "net sales", "Net Sales"', 'Net Sales', '"Net Sales"', 'postgresql', offline],
    ["SELECT 用户编号; SELECT '用户编号', 用户编号2, /* 用户编号 */ 用户编号", '用户编号', '用户编号', 'mysql', offline],
    ['SELECT UPPER_CASE; SELECT upper_case', 'upper_case', 'UPPER_CASE', 'mysql', offline],
  ]) {
    const result = await identifierJump(language, context, sql, sql.lastIndexOf(word))
    const from = sql.indexOf(name)
    assert.deepEqual(result, { from, to: from + name.length }, sql)
  }
  const sql = "SELECT 'missing', missing, /* missing */ 1 -- missing"
  assert.equal(await identifierJump('postgresql', offline, sql, sql.indexOf('missing,')), undefined)
  for (const text of ["'missing", '/* missing', '-- missing', 'SELECT'])
    assert.equal(identifierJump('postgresql', hints, sql, sql.indexOf(text) + text.length - 1), undefined)
})

test('Doris and StarRocks jumps isolate databases with identical names across catalogs and support legacy connections', async () => {
  for (const engine of ['doris', 'starrocks']) {
    const internal = { ...book, catalog: 'shop', schema: 'internal' }
    const lake = { ...internal, schema: 'lake' }
    const legacy = { ...internal, schema: '' }
    const session = { tables: () => [lake, internal], connection: () => internal,
      describe: async () => new Map([[objectKey(lake), [title]], [objectKey(internal), [key]]]) }
    assert.equal(await resolveTable(engine, session, ['books']), internal)
    assert.equal(await resolveTable(engine, session, ['shop', 'books']), internal)
    assert.equal(await resolveTable(engine, session, ['lake', 'shop', 'books']), lake)
    const sql = 'SELECT l.title FROM lake.shop.books l'
    assert.equal((await identifierJump(engine, session, sql, sql.indexOf('title'))).column, title)
    const legacySession = { tables: () => [legacy], connection: () => legacy }
    assert.equal(await resolveTable(engine, legacySession, ['shop', 'books']), legacy)
    const switched = { ...session, connection: () => ({ schema: 'shop', catalog: '' }),
      lookup: async () => assert.fail('a catalog name is not a default database') }
    await assert.rejects(resolveTable(engine, switched, ['books']), /未找到表/)
    const remote = { ...session, tables: () => [lake], lookup: async (path, exact, source) => {
      assert.deepEqual(path, ['internal', 'shop', 'books'])
      assert.equal(exact, true)
      assert.equal(source, internal)
      return [internal]
    } }
    assert.equal(await resolveTable(engine, remote, ['shop', 'books']), internal)
  }
})

test('a split script keeps independent selections and a single history across panes', () => {
  let primary = EditorState.create({ doc: 'SELECT id', extensions: primaryHistory })
  primary = primary.update({ changes: { from: 9, insert: ' FROM books' }, selection: { anchor: 3 } }).state
  let other = EditorState.create({ doc: primary.doc, selection: EditorSelection.single(7, 9) })
  const change = other.update({ changes: { from: 7, to: 9, insert: 'title' }, selection: { anchor: 12 } })
  other = change.state
  primary = mirrorEdits(primary, [change])[0].state
  assert.equal(primary.doc.toString(), 'SELECT title FROM books')
  assert.equal(primary.selection.main.head, 3)
  assert.equal(other.selection.main.head, 12)
  assert.deepEqual(mirrorEdits(primary, [other.update({ selection: { anchor: 4 } })]), [])
  const dispatch = transaction => {
    primary = transaction.state
    other = mirrorEdits(other, [transaction])[0].state
    assert.ok(primary.doc.eq(other.doc))
  }
  assert.ok(undo({ state: primary, dispatch }))
  assert.equal(other.doc.toString(), 'SELECT id FROM books')
  assert.ok(undo({ state: primary, dispatch }))
  assert.equal(other.doc.toString(), 'SELECT id')
  assert.ok(redo({ state: primary, dispatch }))
  assert.ok(redo({ state: primary, dispatch }))
  assert.equal(other.doc.toString(), 'SELECT title FROM books')
})
