import { test } from 'node:test'
import assert from 'node:assert/strict'
import { EditorState, EditorSelection } from '@codemirror/state'
import { undo, redo } from '@codemirror/commands'
import { cleanupSQL } from '../src/database/sqlCleanup.ts'
import { mirrorEdits, primaryHistory } from '../src/database/sqlSplit.ts'

function unquote(doc, engine = 'generic') {
  return cleanupSQL(EditorState.create({ doc }), engine, 'identifiers')?.newDoc.toString() ?? doc
}

test('escape follows the active dialect and distinguishes qualified names from SQL syntax and literals', () => {
  for (const [engine, doc, expected] of [
    ['mysql', 'SELECT u.order, COUNT(u.id) AS total FROM shop.user u GROUP BY u.order ORDER BY total DESC',
      'SELECT `u`.`order`, COUNT(`u`.`id`) AS `total` FROM `shop`.`user` `u` GROUP BY `u`.`order` ORDER BY `total` DESC'],
    ['postgresql', 'SELECT Mixed::text, "Exact", $$select name$$ FROM Public.Books WHERE id = $1',
      'SELECT "mixed"::text, "Exact", $$select name$$ FROM "public"."books" WHERE "id" = $1'],
    ['postgresql', 'INSERT INTO books (id) VALUES (1) ON CONFLICT(id) DO UPDATE SET id=EXCLUDED.id',
      'INSERT INTO "books" ("id") VALUES (1) ON CONFLICT("id") DO UPDATE SET "id"="excluded"."id"'],
    ['postgresql', 'SELECT a.id FROM ONLY public.users a JOIN LATERAL generate_series(1,2) g ON true',
      'SELECT "a"."id" FROM ONLY "public"."users" "a" JOIN LATERAL generate_series(1,2) "g" ON true'],
    ['mysql', 'SELECT user, order, desc FROM group ORDER BY user DESC',
      'SELECT `user`, `order`, `desc` FROM `group` ORDER BY `user` DESC'],
    ['oracle', "SELECT e.name, fn_test_salary(e.salary), SYSDATE, q'[name]' FROM test_employee e WHERE e.id = :id",
      'SELECT "E"."NAME", fn_test_salary("E"."SALARY"), SYSDATE, q\'[name]\' FROM "TEST_EMPLOYEE" "E" WHERE "E"."ID" = :id'],
    ['sqlserver', "SELECT TOP 10 t.name, [age], N'文字' FROM dbo.Users t WHERE t.id = @id",
      "SELECT TOP 10 [t].[name], [age], N'文字' FROM [dbo].[Users] [t] WHERE [t].[id] = @id"],
    ['mysql', "INSERT INTO books(id,name) VALUES (?, 'demo'); UPDATE books SET name=:name WHERE id=10; -- name",
      "INSERT INTO `books`(`id`,`name`) VALUES (?, 'demo'); UPDATE `books` SET `name`=:name WHERE `id`=10; -- name"],
    ['h2', 'SELECT b.id FROM books b LEFT JOIN publishers p ON p.id = b.publisher_id',
      'SELECT "B"."ID" FROM "BOOKS" "B" LEFT JOIN "PUBLISHERS" "P" ON "P"."ID" = "B"."PUBLISHER_ID"'],
  ]) {
    const result = cleanupSQL(EditorState.create({ doc }), engine, 'escape').state
    assert.equal(result.doc.toString(), expected)
    assert.equal(cleanupSQL(result, engine, 'escape'), undefined, engine)
  }
})

test('escaping one or more selected words preserves exact case, selection orientation and context', () => {
  const doc = "SELECT 'Inside', User, customer, Mixed, already, \"quoted\" FROM products /* hidden */"
  const values = ['Inside', 'User', 'cust', 'Mixed', 'quoted', 'hidden']
  const ranges = values.map(value => EditorSelection.range(doc.indexOf(value) + value.length, doc.indexOf(value)))
  const state = EditorState.create({ doc, selection: EditorSelection.create(ranges, 3),
    extensions: EditorState.allowMultipleSelections.of(true) })
  const result = cleanupSQL(state, 'postgresql', 'escape').state
  assert.equal(result.doc.toString(), "SELECT 'Inside', \"User\", customer, \"Mixed\", already, \"quoted\" FROM products /* hidden */")
  assert.equal(result.selection.mainIndex, 3)
  assert.ok(result.selection.main.anchor > result.selection.main.head)
  assert.equal(result.sliceDoc(result.selection.main.from, result.selection.main.to), '"Mixed"')
})

test('escape leaves procedure bodies, literals, binds, hints and line comments alone', () => {
  for (const [engine, doc] of [
    ['oracle', 'BEGIN :NEW.NAME := my_func(:OLD.NAME); END;\n/'],
    ['mysql', "SELECT 1e10, CURRENT_DATE, 'abc', `ab`, ? /*+ note */ #just_text"],
    ['postgresql', "SELECT E'it\\'s ok', $tag$SELECT a FROM b;$tag$, $1, count(*) -- note"],
  ]) assert.equal(cleanupSQL(EditorState.create({ doc }), engine, 'escape'), undefined)
})

test('removes only the delimiters of plain quoted names, including pasted qualified paths', () => {
  for (const [language, source, expected] of [
    ['sqlserver', 'SELECT [u].[用户编号] AS [编号] FROM [shop].[dbo].[Users] [u]', 'SELECT u.用户编号 AS 编号 FROM shop.dbo.Users u'],
    ['sqlserver', 'SELECT[id]FROM[#temp]', 'SELECT id FROM #temp'],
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
    ['sqlserver', "SELECT N'it''s [id]', [has]]bracket], [Gross sales] /* [inside] */ -- [note]"],
    ['mysql', "SELECT \"value\", 'a\\' `raw`', `a``b` FROM t WHERE col=\"abc\" # `id`"],
    ['hive', 'SELECT "value" FROM t WHERE name="abc"'],
    ['oracle', "SELECT q'[isn''t \"data\"]' FROM dual"],
    ['sql', 'SELECT "unfinished'],
    ['sqlserver', 'SELECT [unfinished'],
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
  for (const action of ['comments', 'identifiers', 'escape']) {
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
