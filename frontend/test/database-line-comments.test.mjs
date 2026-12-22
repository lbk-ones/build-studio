import test from 'node:test'
import assert from 'node:assert/strict'
import { ChangeSet, Text } from '@codemirror/state'
import { splitSQL, sqlLineCommentEdits } from '../src/database/sqlScript.ts'

function remove(text, language = 'sql', ranges) {
  const edits = sqlLineCommentEdits(text, language, ranges)
  let end = 0
  for (const edit of edits) {
    assert.ok(edit.from >= end && edit.to > edit.from && edit.to <= text.length)
    assert.equal(edit.insert, '')
    if (ranges) assert.ok(ranges.some(range => range.from <= edit.from && range.to >= edit.to))
    end = edit.to
  }
  return ChangeSet.of(edits, text.length).apply(Text.of(text.split('\n'))).toString()
}

test('removes complete lines and trailing comments without reformatting the surrounding SQL', () => {
  for (const eol of ['\n', '\r\n', '\r']) {
    const source = ['  -- heading', '  SELECT  1,\t -- comment', '\t-- field', '    2;', '', '  SELECT 3;--last', ' -- a', '-- b'].join(eol)
    const expected = ['  SELECT  1,', '    2;', '', '  SELECT 3;'].join(eol)
    assert.equal(remove(source), expected)
    assert.equal(remove(source + eol), expected + eol)
    assert.equal(remove('-- a' + eol + '   -- b'), '')
  }
  assert.equal(remove('SELECT 1;\r\n-- a\nSELECT 2;\t '), 'SELECT 1;\r\nSELECT 2;\t ')
  assert.equal(remove('SELECT 1; -- x\n-- y'), 'SELECT 1;')
  assert.equal(remove('\uFEFF　-- header\nSELECT 1;　-- tail'), '\uFEFFSELECT 1;')
  assert.equal(remove('\uFEFF-- header\n-- note'), '\uFEFF')
  assert.equal(remove('  --'), '')
  assert.equal(remove(''), '')
})

test('keeps string contents, escaped quotes, quoted identifiers, block comments and PostgreSQL dollar bodies', () => {
  for (const [language, sql] of [
    ['sql', `SELECT 'x''--inside', "a""--b", $$-- body\n-- another$$`],
    ['postgresql', String.raw`SELECT E'it\'s -- safe', $proc$BEGIN
-- internal SQL
END$proc$, /* outside /* -- nested */ -- outer */ 1`],
    ['transactsql', `SELECT [item]]--name], N'--文本', /* /* a */ -- nested */ 1`],
    ['sqlite', "SELECT [--id], `a--b`, '--'"],
    ['mysql', "SELECT `x``--name`, 'abc\\'--quoted', /*+ -- hint */ 1"],
    ['plsql', `SELECT q'[it's -- text]', Q'{--more}' FROM dual`],
    ['dm', `SELECT q'!it''s -- DM!' FROM dual`],
    ['clickhouse', 'SELECT $x$-- raw$x$, `--field`'],
  ]) {
    const input = sql + '   -- remove this'
    assert.equal(remove(input, language), sql, language)
    assert.deepEqual(sqlLineCommentEdits(sql, language), [], language)
  }
  assert.equal(remove("SELECT 'unclosed\n-- inside", 'postgresql'), "SELECT 'unclosed\n-- inside")
  assert.equal(remove('SELECT 1 /* open\n-- inside'), 'SELECT 1 /* open\n-- inside')
})

test('preserves MySQL arithmetic, hash comments, executable blocks and custom statement delimiters', () => {
  const input = 'DELIMITER $$\nSELECT 10--2, a--b, 5- -1, 3--(4) /*!-- code */$$\t-- remove\n' +
    'DELIMITER ;\nSELECT x# -- keep\nFROM t # -- keep\nWHERE n=7; --\tremove'
  for (const language of ['mysql', 'mariadb', 'tidb']) {
    assert.equal(remove(input, language), input.replace('\t-- remove', '').replace(' --\tremove', ''), language)
    assert.equal(remove('DELIMITER --\nSELECT 1--\nDELIMITER ;', language), 'DELIMITER --\nSELECT 1--\nDELIMITER ;')
  }
  for (const language of ['doris', 'starrocks', 'opengauss-b', 'clickhouse']) {
    assert.equal(remove('SELECT 5--no space\nFROM t # -- keep', language), 'SELECT 5\nFROM t # -- keep')
  }
})

test('keeps Db2, SQL Server and slash separators and optimizer hints, removing ordinary trailing notes', () => {
  const db2 = '--#SET TERMINATOR @\nVALUES 1@ -- note\n--#set terminator ;\n--#SET SQLCOMPAT DB2\nVALUES 2;'
  assert.equal(remove(db2, 'db2'), db2.replace(' -- note', ''))
  const script = "SELECT '--' AS [--id]\r\n  go\t-- first  \r\nSELECT 2\r\nGO -- second"
  for (const language of ['transactsql', 'tsql']) {
    assert.equal(remove(script, language), "SELECT '--' AS [--id]\r\n  go\r\nSELECT 2\r\nGO")
  }
  const block = 'BEGIN\n  NULL; -- body\nEND;\n  / -- end\nSELECT --+ FULL(t)\n * FROM t; -- trailing'
  for (const language of ['plsql', 'dm', 'opengauss']) {
    assert.equal(remove(block, language), 'BEGIN\n  NULL;\nEND;\n  /\nSELECT --+ FULL(t)\n * FROM t;')
  }
})

test('uses original UTF-16 offsets and full-document lexical context for multiple selections', () => {
  const text = "SELECT '🪶\n-- protected\n';  -- first\n/*\n-- block\n*/\n -- second\nSELECT 3; -- partial"
  const ranges = [
    { from: text.indexOf('-- protected'), to: text.indexOf('\n/*') },
    { from: text.indexOf('-- block'), to: text.indexOf('SELECT 3') },
    { from: text.indexOf('-- partial'), to: text.length - 1 },
  ]
  const edits = sqlLineCommentEdits(text, 'postgresql', ranges)
  assert.deepEqual(edits, [
    { from: text.indexOf('  -- first'), to: text.indexOf('\n/*'), insert: '' },
    { from: text.indexOf(' -- second'), to: text.indexOf('SELECT 3'), insert: '' },
  ])
  assert.equal(remove(text, 'postgresql', ranges), text.replace('  -- first', '').replace(' -- second\n', ''))
  assert.equal(remove(text, 'postgresql', []), text)
})

test('does not erase unselected indentation, line breaks, or partial comments', () => {
  const text = 'a\r\n  -- note\r\nb'
  assert.equal(remove(text, 'sql', [{ from: 5, to: 12 }]), 'a\r\n  \r\nb')
  assert.equal(remove(text, 'sql', [{ from: 3, to: 12 }]), 'a\r\n\r\nb')
  assert.equal(remove(text, 'sql', [{ from: 3, to: 14 }]), 'a\r\nb')
  assert.equal(remove(text, 'sql', [{ from: 1, to: 12 }]), 'a\r\nb')
  assert.equal(remove(text, 'sql', [{ from: 6, to: 14 }]), text)
  assert.equal(remove(text, 'sql', [{ from: 3, to: 8 }, { from: 8, to: 14 }]), text)
  assert.equal(remove('SELECT 1   -- note', 'sql', [{ from: 11, to: 18 }]), 'SELECT 1   ')
})

test('comment discovery never rewrites the statements submitted by normal splitting', () => {
  const sql = 'SELECT /*+ hint */ * FROM t -- keep for execution\nWHERE id=2;\n-- new\nUPDATE t SET id=3;'
  const before = splitSQL(sql, 'postgresql')
  assert.equal(remove(sql, 'postgresql'), 'SELECT /*+ hint */ * FROM t\nWHERE id=2;\nUPDATE t SET id=3;')
  assert.deepEqual(splitSQL(sql, 'postgresql'), before)
  assert.deepEqual(before.map(s => [s.verb, s.write]), [['SELECT', false], ['UPDATE', true]])
  assert.ok(before[0].sql.includes('-- keep for execution'))
})
