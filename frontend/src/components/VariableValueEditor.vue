<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { defaultKeymap, history, historyKeymap } from '@codemirror/commands'
import { defaultHighlightStyle, syntaxHighlighting } from '@codemirror/language'
import { Compartment, EditorState, Transaction } from '@codemirror/state'
import { EditorView, keymap, lineNumbers, placeholder } from '@codemirror/view'
import { variableValueTypes } from '../variableValueTypes'

const props = defineProps<{ modelValue: string; valueType: string; disabled: boolean }>()
const emit = defineEmits<{ 'update:modelValue': [value: string] }>()
const container = ref<HTMLElement>()
const languageProblem = ref('')
const language = new Compartment()
const editability = new Compartment()
const plainText = [placeholder('例如 app-${current.date}')]
let editor: EditorView | undefined
let languageRequest = 0

function editingExtensions() {
  return [EditorState.readOnly.of(props.disabled), EditorView.editable.of(!props.disabled)]
}

async function setLanguage() {
  const view = editor
  if (!view) return
  const request = ++languageRequest
  const type = variableValueTypes.find(item => item.id === props.valueType)
  languageProblem.value = ''
  view.dispatch({ effects: language.reconfigure(plainText) })
  if (!type?.language) return
  try {
    const support = await type.language.load()
    if (request !== languageRequest) return
    view.dispatch({
      effects: language.reconfigure([support, syntaxHighlighting(defaultHighlightStyle), lineNumbers()]),
    })
  } catch {
    if (request === languageRequest) languageProblem.value = '语法高亮加载失败，可继续编辑纯文本。'
  }
}

onMounted(() => {
  editor = new EditorView({
    parent: container.value,
    doc: props.modelValue,
    extensions: [
      EditorView.contentAttributes.of({ id: 'global-variable-value', 'aria-label': '变量值', spellcheck: 'false' }),
      EditorView.lineWrapping,
      history(),
      keymap.of([...defaultKeymap, ...historyKeymap]),
      language.of(plainText),
      editability.of(editingExtensions()),
      EditorView.updateListener.of(update => {
        if (update.docChanged) emit('update:modelValue', update.state.doc.toString())
      }),
    ],
  })
  void setLanguage()
})

watch(() => props.valueType, setLanguage)
watch(() => props.disabled, () => editor?.dispatch({ effects: editability.reconfigure(editingExtensions()) }))
watch(() => props.modelValue, value => {
  if (!editor || value === editor.state.doc.toString()) return
  editor.dispatch({
    changes: { from: 0, to: editor.state.doc.length, insert: value },
    annotations: Transaction.addToHistory.of(false),
  })
})

onBeforeUnmount(() => {
  languageRequest++
  editor?.destroy()
})
</script>

<template>
  <div ref="container" class="variable-editor" />
  <small v-if="languageProblem" role="status">{{ languageProblem }}</small>
</template>

<style scoped>
.variable-editor { width: 100%; min-width: 0; }
.variable-editor :deep(.cm-editor) {
  height: clamp(180px, 38dvh, 360px);
  overflow: hidden;
  border: 1px solid var(--ep-border-color);
  border-radius: var(--ep-border-radius-base);
  font-size: 13px;
  line-height: 1.55;
}
.variable-editor :deep(.cm-focused) { border-color: var(--ep-color-primary); outline: none; }
.variable-editor :deep(.cm-content) { padding: 8px 0; }
.variable-editor :deep(.cm-line) { padding-inline: 10px; }
</style>
