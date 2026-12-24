<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch, nextTick } from 'vue'
import { acceptCompletion, autocompletion, closeBrackets, closeBracketsKeymap, completionKeymap, snippet, snippetCompletion, startCompletion, type CompletionContext } from '@codemirror/autocomplete'
import { defaultKeymap, historyKeymap, indentWithTab } from '@codemirror/commands'
import { bracketMatching, foldGutter, foldKeymap, indentOnInput, HighlightStyle, syntaxHighlighting } from '@codemirror/language'
import { keywordCompletionSource } from '@codemirror/lang-sql'
import { highlightSelectionMatches, openSearchPanel, search, searchKeymap } from '@codemirror/search'
import { EditorState, EditorSelection, type Extension, type Transaction } from '@codemirror/state'
import { drawSelection, EditorView, highlightActiveLine, highlightActiveLineGutter, keymap, lineNumbers, placeholder, rectangularSelection } from '@codemirror/view'
import { tags } from '@lezer/highlight'
import type { Column, DBObject } from './api'
import { dialect, scopeNames, viewKind } from './dialect'
import ResizeHandle from './ResizeHandle.vue'
import SqlEditorHints from './SqlEditorHints.vue'
import { sqlCharacterAt, useSqlHover } from './sqlHover'
import { sqlFontSize, zoomSqlFont } from './sqlFont'
import { clearScript, lineBelow, mirrorEdits, primaryHistory, sharedHistory } from './sqlSplit'
import { sqlStatementSelection } from './sqlSelection'
import { codeOnly, expandStar, identifierJump, irisCompletion, metadataSource, parserFor, type Hints } from './sqlCompletion'
import { formatSQL } from './sqlFormat'
import { cleanupSQL, type SQLCleanup } from './sqlCleanup'
import { templatesFor } from './sqlTemplates'
import { commandHint, nativeStatement } from './nativeCommands'
import { nativeCommandText, nativeCompletion, nativeLanguage } from './nativeEditor'
import { nativeEngine } from './engineTemplate'
import { selectSQL, type RunMode, type Statement } from './sqlScript'

type Document = { sql: string }
const props = defineProps<{
  doc: Document
  engine: string
  version?: string
  split?: boolean
  connection?: { catalog: string, schema: string }
  readonly?: boolean
  tables?: DBObject[]
  describe?: (tables: DBObject[]) => Promise<Map<string, Column[]>>
  lookup?: Hints['lookup']
}>()
const emit = defineEmits<{
  change: [sql: string]
  run: [mode: RunMode, statements: Statement[], started: number]
  save: []
  structure: [table: DBObject, column?: string]
  position: [line: number, column: number, selection: number]
  error: [message: string]
}>()

const host = ref<HTMLElement>()
const peerHost = ref<HTMLElement>()
const ratio = ref(50)
const { language } = dialect(props.engine)
const native = nativeEngine(props.engine)
const parser = parserFor(props.engine)
const syntax = native ? nativeLanguage(props.engine) : parser.extension
type Snapshot = { state: EditorState, scroll: ReturnType<EditorView['scrollSnapshot']> }
const states = new WeakMap<Document, { left: Snapshot, right?: Snapshot, activeRight: boolean, ratio: number }>()
// Browsers report zero scroll offsets when a result or structure tab
// hides this editor. Keep the last visible anchor for a later tab switch.
const lastScroll = new WeakMap<EditorView, Snapshot['scroll']>()
let primary: EditorView
let secondary: EditorView | undefined
// All toolbar actions and emitted positions follow the last active pane.
let view: EditorView | undefined
const snippets = (native ? [] : templatesFor(props.engine)).map(({ label, text, detail }) =>
  snippetCompletion(text, { label, detail, type: 'text' }))
const theme = HighlightStyle.define([
  { tag: tags.keyword, color: '#5743c7', fontWeight: '650' },
  { tag: [tags.string, tags.regexp], color: '#107548' },
  { tag: [tags.number, tags.bool, tags.null], color: '#b55311' },
  { tag: [tags.typeName, tags.standard(tags.name), tags.propertyName], color: '#0c7394' },
  { tag: [tags.comment], color: '#778398', fontStyle: 'italic' },
  { tag: [tags.operator, tags.punctuation], color: '#536183' },
])


function snippetSource(context: CompletionContext) {
  const match = context.matchBefore(/[A-Za-z]+/)
  if (!match || (match.from > 0 && context.state.sliceDoc(match.from - 1, match.from) === '.')) return null
  return { from: match.from, options: snippets, validFor: /^[A-Za-z]*$/ }
}

const hints: Hints = {
  tables: () => props.tables,
  connection: () => props.connection,
  lookup: (path, exact, source) => props.lookup?.(path, exact, source) ?? Promise.resolve([]),
  describe: tables => props.describe?.(tables) ?? Promise.resolve(new Map()),
}
const metadata = metadataSource(props.engine, hints)
const { tip, events: hoverEvents, clear: clearHover } = useSqlHover(props.engine, hints)

async function expand(target: EditorView) {
  const { state } = target
  const doc = props.doc
  const { head } = state.selection.main
  if (!props.describe) return emit('error', '请在已连接的查询窗口展开字段')
  try {
    const change = await expandStar(props.engine, hints, state.doc.toString(), head)
    if (view !== target || doc !== props.doc || state.doc !== target.state.doc || target.state.selection.main.head !== head) return
    target.dispatch({ changes: change, selection: EditorSelection.cursor(change.from + change.insert.length),
      scrollIntoView: true, userEvent: 'input.complete' })
  } catch (error) { if (doc === props.doc && view === target) emit('error', (error as Error).message) }
}

let jumpRequest = 0
const sqlMouse = EditorView.domEventHandlers({
  scroll(_, target) {
    if (target.dom.getClientRects().length) lastScroll.set(target, target.scrollSnapshot())
  },
  focus(_, target) {
    view = target
    position(target.state)
  },
  mousedown(event, target) {
    const ticket = ++jumpRequest
    if (event.button !== 0 || !(event.target instanceof Element) || !event.target.closest('.cm-content')) return false
    view = target
    if (native || props.readonly || !(event.ctrlKey || event.metaKey) || event.detail !== 1 || event.shiftKey || event.altKey) return false
    const hit = sqlCharacterAt({ view: target, x: event.clientX, y: event.clientY })
    if (!hit) return false
    const { doc, selection } = target.state
    const connection = props.connection
    const pending = identifierJump(props.engine, hints, doc.toString(), hit.pos)
    if (!pending) return false
    event.preventDefault()
    void pending.then(match => {
      if (!match || ticket !== jumpRequest || target !== view || props.connection !== connection ||
          doc !== target.state.doc || !selection.eq(target.state.selection) || !target.dom.getClientRects().length) return
      if ('table' in match) return emit('structure', match.table, match.column?.name)
      const range = EditorSelection.range(match.from, match.to)
      target.dispatch({ selection: range, effects: EditorView.scrollIntoView(range, { y: 'center' }), userEvent: 'select' })
      target.focus()
    })
    return true
  },
})

function run(mode: RunMode = 'statement') {
  if (!view || props.readonly) return
  const started = performance.now()
  if (mode !== 'script' && view.state.selection.ranges.length > 1)
    return emit('error', '请在编辑器中单击以结束多处选择，再运行当前语句')
  const { from, to } = view.state.selection.main
  if (native) {
    const text = nativeCommandText(view.state)
    if (!text.trim()) return emit('error', '请输入或选中一条命令')
    try { emit('run', 'statement', [nativeStatement(props.engine, text)], started) }
    catch { emit('error', '请输入有效的 JSON 命令') }
    return
  }
  const statements = selectSQL(view.state.doc.toString(), language, from, to, mode)
  if (!statements.length) return emit('error', '请在编辑器内输入或选中 SQL')
  if (mode === 'explain' && statements.length !== 1) return emit('error', '执行计划只支持单条语句')
  emit('run', mode, statements, started)
}

function selected() {
  if (!view) return ''
  const { from, to } = view.state.selection.main
  return from === to ? view.state.doc.toString() : view.state.sliceDoc(from, to)
}

async function format() {
  if (native) return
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

function cleanup(action: SQLCleanup) {
  const target = view
  if (!target || native || props.readonly) return false
  const edit = cleanupSQL(target.state, props.engine, action)
  if (edit) target.dispatch(edit)
  target.focus()
  return !!edit
}

function clear() {
  if (view && !props.readonly && clearScript(view)) view.focus()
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
function createState(doc: string | EditorState['doc'], peer = false) {
  const extensions: Extension[] = [
    phrases, sqlMouse, native ? [] : EditorView.mouseSelectionStyle.of((view, event) => sqlStatementSelection(view, event, language)),
    lineNumbers(), foldGutter(),
    drawSelection(), bracketMatching(), rectangularSelection(),
    syntax, syntaxHighlighting(theme), search({ top: true }),
    EditorView.contentAttributes.of({ spellcheck: 'false', 'aria-label': props.readonly ? '对象 DDL' :
      (native ? '命令编辑器' : 'SQL 编辑器') + (peer ? '右侧' : '') }),
    EditorView.updateListener.of(update => {
      if (update.docChanged) clearHover()
      if (update.docChanged && !props.readonly && !peer) emit('change', update.state.doc.toString())
      if (update.view === view && (update.docChanged || update.selectionSet)) position(update.state)
    }),
  ]
  if (!props.readonly) extensions.push(
    EditorState.allowMultipleSelections.of(true), peer ? sharedHistory(() => primary) : primaryHistory,
    !native && props.describe ? hoverEvents : [], highlightActiveLine(), highlightActiveLineGutter(),
    highlightSelectionMatches(), indentOnInput(), closeBrackets(),
    placeholder(commandHint(props.engine, props.version) || '输入 SQL，双击选词，三击选中整条语句'),
    autocompletion({
      override: native ? [nativeCompletion(props.engine, () => ({
        version: props.version, catalog: props.connection?.catalog, objects: props.tables,
      }))] : [codeOnly(keywordCompletionSource(parser, true)), metadata, codeOnly(snippetSource),
        ...(language === 'iris' ? [codeOnly(irisCompletion)] : [])],
      maxRenderedOptions: 40, activateOnTypingDelay: 180, defaultKeymap: false,
    }),
    keymap.of([
      lineBelow,
      { key: 'Alt-Enter', run: target => { if (native) return false; void expand(target); return true } },
      { key: 'Mod-Enter', run: () => { run(); return true } },
      { key: 'Mod-Shift-Enter', run: () => { run('script'); return true } },
      { key: 'Mod-Shift-f', run: () => { void format(); return true } },
      { key: 'Mod-s', run: () => { emit('save'); return true } },
      { key: 'Alt-/', run: startCompletion },
      ...completionKeymap, ...closeBracketsKeymap, ...(peer ? [] : historyKeymap), { key: 'Tab', run: acceptCompletion }, indentWithTab,
    ]),
  )
  else extensions.push(EditorState.readOnly.of(true))
  extensions.push(keymap.of([...searchKeymap, ...foldKeymap, ...defaultKeymap]))
  return EditorState.create({ doc, extensions })
}

function dispatchTransactions(transactions: readonly Transaction[], source: EditorView) {
  source.update(transactions)
  const peer = source === primary ? secondary : primary
  if (!peer || !transactions.some(t => t.docChanged)) return
  // Calling update directly avoids dispatching the same edit back to its origin.
  peer.update(mirrorEdits(peer.state, transactions))
}
function snapshot(target: EditorView): Snapshot {
  const cached = !target.dom.getClientRects().length && lastScroll.get(target)
  return { state: target.state, scroll: cached || target.scrollSnapshot() }
}
function restore(target: EditorView, saved?: Snapshot) {
  if (saved) lastScroll.set(target, saved.scroll)
  else lastScroll.delete(target)
  target.dispatch({ effects: saved?.scroll ?? EditorView.scrollIntoView(0, { x: 'start', y: 'start' }) })
}
function openPeer(saved?: Snapshot) {
  const state = saved?.state ?? createState(primary.state.doc, true)
  if (secondary) secondary.setState(state)
  else secondary = new EditorView({ state, parent: peerHost.value, dispatchTransactions })
}
function closePeer() {
  secondary?.destroy()
  secondary = undefined
  view = primary
}
onMounted(() => {
  primary = view = new EditorView({ state: createState(props.doc.sql), parent: host.value, dispatchTransactions })
  if (props.split) openPeer()
  position(view.state)
})
watch([() => props.doc, () => props.split], ([doc, split], [old]) => {
  if (!view) return
  jumpRequest++
  clearHover()
  if (doc !== old) {
    if (!props.readonly) states.set(old, { left: snapshot(primary), right: secondary && snapshot(secondary),
      activeRight: view === secondary, ratio: ratio.value })
    const saved = states.get(doc)
    primary.setState(saved?.left.state ?? createState(doc.sql))
    ratio.value = saved?.ratio ?? 50
    if (split) openPeer(saved?.right)
    else closePeer()
    view = saved?.activeRight && secondary ? secondary : primary
    void nextTick(() => {
      if (!view || props.doc !== doc) return
      restore(primary, saved?.left)
      if (secondary) restore(secondary, saved?.right)
    })
  } else if (split) openPeer()
  else {
    // Collapsing the split keeps the active editor's cursor and scroll.
    if (view === secondary) {
      primary.dispatch({ selection: view.state.selection, effects: view.scrollSnapshot() })
    }
    closePeer()
  }
  position(view.state)
})
function focus() {
  view?.requestMeasure()
  view?.focus()
}
watch(sqlFontSize, () => {
  clearHover()
  primary.requestMeasure()
  secondary?.requestMeasure()
}, { flush: 'post' })
onBeforeUnmount(() => { secondary?.destroy(); primary?.destroy(); view = undefined })
defineExpose({ run, insert, insertTemplate, selected, format, cleanup, clear, find, focus })
</script>

<template>
  <div class="sql-editor" :style="{ '--sql-font-size': sqlFontSize + 'px', gridTemplateColumns: split ? ratio + '% 4px minmax(0,1fr)' : 'minmax(0,1fr)' }"
    @wheel.capture="zoomSqlFont" @mouseleave="clearHover">
    <div ref="host" class="sql-pane">
      <SqlEditorHints v-if="!readonly" :connected="!!connection" :expand="!!describe" :native="native" />
    </div>
    <ResizeHandle v-if="split" v-model="ratio" percentage :min="20" :max="80" :reset="50" aria-label="调整编辑窗口宽度" />
    <div v-show="split" ref="peerHost" class="sql-pane">
      <SqlEditorHints v-if="split && !readonly" :connected="!!connection" :expand="!!describe" :native="native" />
    </div>
    <div v-if="tip" class="sql-hover-tip" role="tooltip" :class="{ above: tip.above }" :style="{ left: tip.left + 'px', top: tip.top + 'px' }">
      <div class="tip-heading">
        <span>{{ tip.column ? '字段' : viewKind(tip.table) || '表' }}</span>
        <b>{{ tip.column?.name || tip.table.name }}</b>
      </div>
      <div class="tip-path">{{ [...scopeNames(engine, tip.table), tip.table.name].join('.') }}</div>
      <div v-if="tip.column" class="tip-info">
        <strong>{{ tip.column.type }}</strong>
        <span v-if="tip.column.primaryKey">主键</span>
        <span v-if="tip.column.autoIncrement">自增</span>
        <span v-if="tip.column.generated">生成列</span>
        <span>{{ tip.column.nullable ? '可为空' : '非空' }}</span>
      </div>
      <p v-if="tip.column ? tip.column.comment : tip.table.comment">{{ tip.column ? tip.column.comment : tip.table.comment }}</p>
      <small v-if="tip.clickable">{{ tip.column ? '单击定位字段' : '单击查看结构' }}</small>
    </div>
  </div>
</template>

<style scoped>
.sql-editor { display: grid; grid-template-rows: minmax(0, 1fr); min-width: 0; min-height: 0; height: 100%; overflow: hidden; background: #fff; }
.sql-pane { position: relative; min-width: 0; min-height: 0; overflow: hidden; container: sql-pane / inline-size; }
/* Follow CodeMirror's actual empty state, even during undo or a document swap. */
.sql-pane:not(:has(.cm-placeholder)) > .sql-hints,
.sql-pane:has(.cm-search, .cm-tooltip-autocomplete) > .sql-hints { display: none; }
.sql-hover-tip {
  position: fixed; z-index: 50; pointer-events: none; background: white; border: 1px solid #dcdfee;
  border-radius: 8px; padding: 10px 12px; max-width: min(330px, calc(100vw - 16px)); color: #363852;
  box-shadow: 0 6px 22px #23284922; overflow-wrap: anywhere; font: 12px/1.5 Inter, "Segoe UI", sans-serif;
}
.sql-hover-tip.above { transform: translateY(-100%); }
.tip-heading, .tip-info { display: flex; align-items: center; gap: 7px; }
.tip-heading b { font-size: 13px; }
.tip-heading > span { white-space: nowrap; font-size: 11px; color: #5144ba; background: #f1efff; border-radius: 4px; padding: 1px 5px; }
.tip-path, .sql-hover-tip p { display: -webkit-box; -webkit-box-orient: vertical; overflow: hidden; }
.tip-path { margin-top: 3px; color: #6e7691; -webkit-line-clamp: 1; }
.tip-info { margin-top: 5px; color: #515c74; }
.tip-info strong { color: #147e75; }
.sql-hover-tip p { margin: 7px 0 0; padding-top: 6px; border-top: 1px solid #eceef6; -webkit-line-clamp: 3; }
.sql-hover-tip small { display: block; margin-top: 5px; color: var(--accent); }
.sql-editor :deep(.cm-editor) { height: 100%; outline: none; }
.sql-editor :deep(.cm-scroller) { font: var(--sql-font-size)/1.72 "Cascadia Mono", "SF Mono", Consolas, monospace; }
.sql-editor :deep(.cm-content) { padding-block: 10px; }
.sql-editor :deep(.cm-line) { padding-inline: 12px; }
.sql-editor :deep(.cm-gutters) { background: #fafbfe; color: #8790a7; border-right: 1px solid #eceef5; }
.sql-editor :deep(.cm-activeLine) { background: #7161da0e; }
.sql-editor :deep(.cm-activeLineGutter) { background: #f1f1fc; color: var(--accent); }
.sql-editor :deep(.cm-selectionBackground) { background: #dcd8f6 !important; }
.sql-editor :deep(.cm-focused .cm-selectionBackground) { background: #c3bcfa !important; }
.sql-editor :deep(.cm-searchMatch) { background: #ffe7a7; border-radius: 2px; }
.sql-editor :deep(.cm-searchMatch-selected) { background: #ffca73; }
.sql-editor :deep(.cm-tooltip) { border: 1px solid #d9dcec; background: white; box-shadow: 0 5px 18px #20233a18; }
.sql-editor :deep(.cm-tooltip.cm-tooltip-autocomplete) { border-radius: 7px; padding: 3px; }
.sql-editor :deep(.cm-tooltip.cm-tooltip-autocomplete > ul) { max-height: 13rem; font: 13px/1.8 "Cascadia Mono", Consolas, monospace; }
.sql-editor :deep(.cm-tooltip.cm-tooltip-autocomplete > ul > li) { padding: 1px 8px 1px 4px; border-radius: 4px; }
.sql-editor :deep(.cm-completionDetail) { font: 11px Inter, "Segoe UI", sans-serif; color: #68718c; margin-left: 12px; }
.sql-editor :deep(.cm-tooltip-autocomplete ul li[aria-selected]) { background: #ece9ff; color: #4434bf; }
.sql-editor :deep(.cm-placeholder) {
  display: inline-block; max-width: max(0px, calc(100cqw - 3em - 24px)); overflow: hidden;
  text-overflow: ellipsis; vertical-align: top; color: #79829b;
}
.sql-editor :deep(.cm-panels) { background: #f8f9fd; border-color: #e5e7f2; max-height: 75%; }
.sql-editor :deep(.cm-panel.cm-search) {
  display: grid; grid-template-columns: minmax(116px, 300px) repeat(3, max-content) 1fr;
  gap: 6px; align-items: center; padding: 9px 40px 9px 12px; overflow-x: auto;
  color: #4c5470; background: #f8f9fd; font: 12px/1.4 Inter, "Segoe UI", "Microsoft YaHei", sans-serif;
}
.sql-editor :deep(.cm-panel.cm-search br) { display: none; }
.sql-editor :deep(.cm-panel.cm-search :is(input,button,label)) { margin: 0; font: inherit; }
.sql-editor :deep(.cm-panel.cm-search :is(.cm-textfield,button)) {
  box-sizing: border-box; height: 27px; border: 1px solid #dcdfee; background: white;
  border-radius: 6px; color: #4c5470; padding: 0 9px; white-space: nowrap; cursor: pointer;
}
.sql-editor :deep(.cm-panel.cm-search input.cm-textfield) { width: 100%; min-width: 0; cursor: text; color: var(--text); }
.sql-editor :deep(.cm-panel.cm-search input.cm-textfield:focus) {
  outline: none; border-color: #8173dc; box-shadow: 0 0 0 2px #6f5fdb1a;
}
.sql-editor :deep(.cm-panel.cm-search [name=replace].cm-textfield) { grid-area: 2 / 1; }
.sql-editor :deep(.cm-panel.cm-search button[name=replace]) { grid-area: 2 / 2; }
.sql-editor :deep(.cm-panel.cm-search button[name=replaceAll]) { grid-area: 2 / 3 / 3 / 5; }
.sql-editor :deep(.cm-panel.cm-search button[name=close]) {
  position: absolute; top: 9px; right: 9px; padding: 0; width: 25px;
  font-size: 18px; border-color: transparent; background: transparent;
}
.sql-editor :deep(.cm-panel.cm-search button:hover) { color: var(--accent-dark); background: #eeebff; border-color: #d6d1fa; }
.sql-editor :deep(.cm-panel.cm-search label) { display: inline-flex; width: max-content; align-items: center; gap: 4px; cursor: pointer; }
.sql-editor :deep(.cm-panel.cm-search label:nth-of-type(1)) { grid-area: 3 / 1; }
.sql-editor :deep(.cm-panel.cm-search label:nth-of-type(2)) { grid-area: 3 / 1; margin-left: 92px; }
.sql-editor :deep(.cm-panel.cm-search label:nth-of-type(3)) { grid-area: 3 / 1 / 4 / 4; margin-left: 155px; }
.sql-editor :deep(.cm-panel.cm-search input[type=checkbox]) { margin: 0; accent-color: var(--accent); }
</style>
