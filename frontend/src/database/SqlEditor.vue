<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch, nextTick } from 'vue'
import { acceptCompletion, autocompletion, closeBrackets, closeBracketsKeymap, completionKeymap, snippet, snippetCompletion, startCompletion, type CompletionContext } from '@codemirror/autocomplete'
import { defaultKeymap, history, historyKeymap, indentWithTab } from '@codemirror/commands'
import { bracketMatching, foldGutter, foldKeymap, indentOnInput, HighlightStyle, syntaxHighlighting } from '@codemirror/language'
import { keywordCompletionSource } from '@codemirror/lang-sql'
import { highlightSelectionMatches, openSearchPanel, search, searchKeymap } from '@codemirror/search'
import { EditorState, EditorSelection, type Extension } from '@codemirror/state'
import { drawSelection, EditorView, highlightActiveLine, highlightActiveLineGutter, keymap, lineNumbers, placeholder, rectangularSelection } from '@codemirror/view'
import { tags } from '@lezer/highlight'
import type { Column, DBObject } from './api'
import { dialect } from './dialect'
import { codeOnly, irisCompletion, metadataSource, parserFor } from './sqlCompletion'
import { formatSQL } from './sqlFormat'
import { templatesFor } from './sqlTemplates'
import { selectSQL, type RunMode, type Statement } from './sqlScript'

type Document = { sql: string }
const props = defineProps<{
  doc: Document
  engine: string
  connection?: { catalog: string, schema: string }
  readonly?: boolean
  tables?: DBObject[]
  describe?: (tables: DBObject[]) => Promise<Map<string, Column[]>>
  lookup?: (path: string[]) => Promise<DBObject[]>
}>()
const emit = defineEmits<{
  change: [sql: string]
  run: [mode: RunMode, statements: Statement[]]
  save: []
  position: [line: number, column: number, selection: number]
  error: [message: string]
}>()

const host = ref<HTMLElement>()
const { language } = dialect(props.engine)
const parser = parserFor(props.engine)
const states = new WeakMap<Document, { state: EditorState, left: number, top: number }>()
let view: EditorView | undefined
const snippets = templatesFor(props.engine).map(({ label, text, detail }) =>
  snippetCompletion(text, { label, detail, type: 'text' }))
const theme = HighlightStyle.define([
  { tag: tags.keyword, color: '#5743c7', fontWeight: '650' },
  { tag: [tags.string, tags.regexp], color: '#107548' },
  { tag: [tags.number, tags.bool, tags.null], color: '#b55311' },
  { tag: [tags.typeName, tags.standard(tags.name)], color: '#0c7394' },
  { tag: [tags.comment], color: '#778398', fontStyle: 'italic' },
  { tag: [tags.operator, tags.punctuation], color: '#536183' },
])


function snippetSource(context: CompletionContext) {
  const match = context.matchBefore(/[A-Za-z]+/)
  if (!match || (match.from > 0 && context.state.sliceDoc(match.from - 1, match.from) === '.')) return null
  return { from: match.from, options: snippets, validFor: /^[A-Za-z]*$/ }
}

const metadata = metadataSource(props.engine, {
  tables: () => props.tables,
  connection: () => props.connection,
  lookup: path => props.lookup?.(path) ?? Promise.resolve([]),
  describe: tables => props.describe?.(tables) ?? Promise.resolve(new Map()),
})

function run(mode: RunMode = 'statement') {
  if (!view || props.readonly) return
  if (mode !== 'script' && view.state.selection.ranges.length > 1)
    return emit('error', '请在编辑器中单击以结束多处选择，再运行当前语句')
  const { from, to } = view.state.selection.main
  const statements = selectSQL(view.state.doc.toString(), language, from, to, mode)
  if (!statements.length) return emit('error', '请在编辑器内输入或选中 SQL')
  if (mode === 'explain' && statements.length !== 1) return emit('error', '执行计划只支持单条语句')
  emit('run', mode, statements)
}

function selected() {
  if (!view) return ''
  const { from, to } = view.state.selection.main
  return from === to ? view.state.doc.toString() : view.state.sliceDoc(from, to)
}

async function format() {
  const target = view
  if (!target || props.readonly) return
  const { state } = target
  const input = selected()
  if (!input.trim()) return
  if (input.length > 256 * 1024) return emit('error', '待格式化脚本较大，请先选中部分语句')
  try {
    const insert = await formatSQL(props.engine, input)
    if (view !== target || state.doc !== target.state.doc) return
    const { from, to, empty } = state.selection.main
    target.dispatch({
      changes: { from: empty ? 0 : from, to: empty ? state.doc.length : to, insert },
      selection: empty ? EditorSelection.cursor(Math.min(insert.length, from)) : EditorSelection.range(from, from + insert.length),
      scrollIntoView: true,
    })
    target.focus()
  } catch (error) { emit('error', '格式化失败，已保留原文。' + String(error)) }
}

function insert(text: string) {
  if (!view || props.readonly) return
  view.dispatch(view.state.replaceSelection(text))
  view.focus()
}

function insertTemplate(text: string) {
  if (!view || props.readonly) return
  const { from, to } = view.state.selection.main
  snippet(text)(view, null, from, to)
  view.focus()
}

function find() { if (view) openSearchPanel(view) }

function position(state: EditorState) {
  const { head, from, to } = state.selection.main
  const line = state.doc.lineAt(head)
  emit('position', line.number, head - line.from + 1, to - from)
}

const phrases = EditorState.phrases.of({
  'Find': '查找', 'Replace': '替换', 'next': '下一个', 'previous': '上一个', 'all': '全部',
  'match case': '区分大小写', 'regexp': '正则', 'by word': '全词', 'replace': '替换',
  'replace all': '全部替换', 'close': '关闭', 'Fold line': '折叠行', 'Unfold line': '展开行',
})
function createState(doc: string) {
  const extensions: Extension[] = [
    phrases, lineNumbers(), foldGutter(), drawSelection(), bracketMatching(), rectangularSelection(),
    parser.extension, syntaxHighlighting(theme), search({ top: true }),
    EditorView.contentAttributes.of({ spellcheck: 'false', 'aria-label': props.readonly ? '对象 DDL' : 'SQL 编辑器' }),
    EditorView.updateListener.of(update => {
      if (update.docChanged && !props.readonly) emit('change', update.state.doc.toString())
      if (update.docChanged || update.selectionSet) position(update.state)
    }),
  ]
  if (!props.readonly) extensions.push(
    EditorState.allowMultipleSelections.of(true), history(), highlightActiveLine(), highlightActiveLineGutter(),
    highlightSelectionMatches(), indentOnInput(), closeBrackets(),
    placeholder('编写 SQL，按 Ctrl + 空格 或 Alt + / 补全'),
    autocompletion({
      override: [codeOnly(keywordCompletionSource(parser, true)), metadata, codeOnly(snippetSource),
        ...(language === 'iris' ? [codeOnly(irisCompletion)] : [])],
      maxRenderedOptions: 40, activateOnTypingDelay: 180, defaultKeymap: false,
    }),
    keymap.of([
      { key: 'Mod-Enter', run: () => { run(); return true } },
      { key: 'Mod-Shift-Enter', run: () => { run('script'); return true } },
      { key: 'Mod-Shift-f', run: () => { void format(); return true } },
      { key: 'Mod-s', run: () => { emit('save'); return true } },
      { key: 'Alt-/', run: startCompletion },
      ...completionKeymap, ...closeBracketsKeymap, ...historyKeymap, { key: 'Tab', run: acceptCompletion }, indentWithTab,
    ]),
  )
  else extensions.push(EditorState.readOnly.of(true))
  extensions.push(keymap.of([...searchKeymap, ...foldKeymap, ...defaultKeymap]))
  return EditorState.create({ doc, extensions })
}

onMounted(() => {
  view = new EditorView({ state: createState(props.doc.sql), parent: host.value })
  position(view.state)
})
watch(() => props.doc, (doc, old) => {
  if (!view) return
  const { state, scrollDOM: { scrollLeft: left, scrollTop: top } } = view
  if (old && !props.readonly) states.set(old, { state, left, top })
  const saved = states.get(doc)
  view.setState(saved?.state ?? createState(doc.sql))
  position(view.state)
  void nextTick(() => {
    if (!view || props.doc !== doc) return
    view.scrollDOM.scrollTop = saved?.top ?? 0
    view.scrollDOM.scrollLeft = saved?.left ?? 0
    view.requestMeasure()
  })
})
onBeforeUnmount(() => { view?.destroy(); view = undefined })
defineExpose({ run, insert, insertTemplate, selected, format, find, focus: () => view?.focus() })
</script>

<template>
  <div ref="host" class="sql-editor" />
</template>

<style scoped>
.sql-editor { min-width: 0; min-height: 0; height: 100%; overflow: hidden; background: #fff; }
.sql-editor :deep(.cm-editor) { height: 100%; outline: none; }
.sql-editor :deep(.cm-scroller) { font: 13px/1.72 "Cascadia Mono", "SF Mono", Consolas, monospace; }
.sql-editor :deep(.cm-content) { padding-block: 10px; }
.sql-editor :deep(.cm-line) { padding-inline: 12px; }
.sql-editor :deep(.cm-gutters) { background: #fafbfe; color: #8790a7; border-right: 1px solid #eceef5; }
.sql-editor :deep(.cm-activeLine), .sql-editor :deep(.cm-activeLineGutter) { background: #f1f1fc; }
.sql-editor :deep(.cm-activeLineGutter) { color: var(--accent); }
.sql-editor :deep(.cm-selectionBackground) { background: #e2ddfc !important; }
.sql-editor :deep(.cm-tooltip) { border: 1px solid #d9dcec; background: white; box-shadow: 0 5px 18px #20233a18; }
.sql-editor :deep(.cm-tooltip-autocomplete > ul) { max-height: 12rem; line-height: 1.8; }
.sql-editor :deep(.cm-tooltip-autocomplete ul li[aria-selected]) { background: #ece9ff; color: #4434bf; }
.sql-editor :deep(.cm-placeholder) { color: #8790a7; }
.sql-editor :deep(.cm-panel.cm-search) { padding: 6px 24px 6px 10px; background: #f9f9fe; font-size: 12px; }
.sql-editor :deep(.cm-panel.cm-search input), .sql-editor :deep(.cm-panel.cm-search button) {
  border-radius: 4px; border: 1px solid #d9dcec; background: white; color: var(--text); padding: 3px 6px;
}
</style>
