<script setup lang="ts">
import { Eraser, MessageSquareOff, Quote, RemoveFormatting } from 'lucide-vue-next'
import { useStudio } from '../studio'
import type { SQLCleanup } from './sqlCleanup'

const props = defineProps<{ disabled: boolean; native?: boolean; clean?: (action: SQLCleanup) => boolean }>()
const emit = defineEmits<{ clear: [] }>()
const studio = useStudio()

function apply(action: SQLCleanup) {
  if (!props.clean || props.disabled) return
  if (!props.clean(action)) {
    studio.tell(action === 'escape' ? '未找到可转义的名称，请选中要加引号的单词' :
      action === 'identifiers' ? '未找到可移除的表名或列名引号' : '未找到完整的 -- 行注释')
  }
}
</script>

<template>
  <div class="sql-cleanup" role="group" aria-label="编辑器清理">
    <template v-if="!native">
      <button type="button" :disabled="disabled" aria-label="转义"
        title="转义 · 按当前方言为选中的名称加引号。无选区时自动处理查询和增删改语句中的标识符。"
        @mousedown.prevent @click="apply('escape')">
        <Quote :size="14" /><span>转义</span>
      </button>
      <button type="button" :disabled="disabled" aria-label="去除转义"
        title="去转义 · 移除表名和列名外的反引号、双引号或方括号。优先处理选区，执行前请核对大小写和保留字。"
        @mousedown.prevent @click="apply('identifiers')">
        <RemoveFormatting :size="14" /><span>去转义</span>
      </button>
      <button type="button" :disabled="disabled" aria-label="去除 -- 行注释"
        title="去注释 · 删除选区或全文中的 -- 行注释，保留字符串、块注释和优化器提示。"
        @mousedown.prevent @click="apply('comments')">
        <MessageSquareOff :size="14" /><span>去注释</span>
      </button>
    </template>
    <button type="button" class="clear" :disabled="disabled" aria-label="清空编辑器"
      title="清空编辑器，确认后可撤销" @mousedown.prevent @click="emit('clear')">
      <Eraser :size="14" /><span>清空</span>
    </button>
  </div>
</template>

<style scoped>
.sql-cleanup, button { display: inline-flex; align-items: center; flex: none; }
.sql-cleanup { border: 1px solid #dce0ef; border-radius: 6px; background: #f6f7fc; padding: 1px; }
button {
  height: 22px; gap: 4px; padding: 0 6px; border: 0; border-radius: 4px; background: transparent;
  font-size: 12px; font-weight: 500; color: #4a536d; white-space: nowrap;
}
.sql-cleanup button svg { flex: none; margin: 0; color: #6655bc; }
button:hover:enabled, button:focus-visible { background: #ebe9fb; color: var(--accent-dark); }
.clear:hover:enabled, .clear:focus-visible { background: #feecec; color: #ba313b; }
.sql-cleanup .clear:hover:enabled svg { color: inherit; }
button:disabled { opacity: .47; cursor: default; }
@container (max-width: 1100px) {
  button span { display: none; }
  button { padding-inline: 5px; }
}
</style>
